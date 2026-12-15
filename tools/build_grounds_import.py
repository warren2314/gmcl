#!/usr/bin/env python3
"""Build the league grounds import migration from the GMCL grounds spreadsheet.

Usage:
    python3 tools/build_grounds_import.py "GMCL Grounds Data.xlsx" > migrations/0107_league_grounds.sql

The spreadsheet has two tables on one sheet:

* the ground list (rows with a GMCL ground code), one row per physical venue;
* a club list ("CLUB NAME" header, repeated several times with identical
  content), which says where each club plays. Some clubs share another
  club's ground, for example Friends United at Alexandra Park.

Grounds are imported as league-wide venues. Club links are staged in
ground_club_import and matched to existing clubs inside the migration, by a
normalised club name, so that the same file works on any database. Rows that
do not match exactly one club stay visible for review on the Grounds page.
"""
import re
import sys

import openpyxl

SOURCE = "GMCL grounds list imported 15 December 2026"

# Spreadsheet club names that differ from the league's club records.
MATCH_NAME_OVERRIDES = {
    "Bolton Deane and Derby Cricket Club": "Deane and Derby",
    "Springhead Cricket ClubC": "Springhead Cricket Club",
}
# Club rows that are not real clubs to link.
SKIP_CLUB_ROWS = {
    "Europa Cricket Club renamed to Flowery": "Renamed to Flowery Field, which has its own row",
}
CLUB_NOTES = {
    "Cheetham Hill United Cricket Club": "Listed as no fixed home; plays at Hollin Lane, Rochdale (Bamford Fieldhouse)",
    "Friends Sporting Club": "Shares Alexandra Park",
    "Friends United Cricket Club": "Shares Alexandra Park",
    "United Stars Cricket Club": "Shares Daisy Hill's ground",
    "Oldham West Cricket Club": "Shares Werneth's ground",
    "Rochdalians Cricket Club": "Plays at St Cuthbert's RC High School",
}
POSTCODE = re.compile(r"^(GIR0AA|[A-Z]{1,2}[0-9][0-9A-Z]?[0-9][A-Z]{2})$")


def clean(value):
    if value is None:
        return ""
    return " ".join(str(value).split()).strip(" ,")


def postcode(value):
    p = clean(value).upper().replace(" ", "")
    if not POSTCODE.match(p):
        return ""
    return p[:-3] + " " + p[-3:]


def w3w(value):
    v = clean(value)
    if not v:
        return ""
    v = re.sub(r"^https?://", "", v)
    if not re.match(r"^what3words\.com/[a-z]+\.[a-z]+\.[a-z]+$", v):
        raise SystemExit(f"unexpected what3words value: {value!r}")
    return "https://" + v


def maps(value):
    v = clean(value)
    return v if v.startswith("https://") else ""


def address(value, pc):
    a = clean(value)
    if pc and a.upper().endswith(pc.upper()):
        a = a[: -len(pc)].strip(" ,")
    return a


def sql(value):
    if value is None:
        return "NULL"
    if isinstance(value, bool):
        return "true" if value else "false"
    return "'" + str(value).replace("'", "''") + "'"


def addr_key(a, pc):
    return (" ".join(a.lower().split()), pc)


def main(path):
    sheet = openpyxl.load_workbook(path, data_only=True).active
    rows = [list(r) for r in sheet.iter_rows(values_only=True)]

    grounds, skipped_grounds = [], []
    club_rows, in_club_table = {}, False
    for r in rows:
        r = (r + [None] * 14)[:14]
        if clean(r[1]) == "CLUB NAME":
            in_club_table = True
            continue
        if not in_club_table:
            code = clean(r[0])
            if not re.match(r"^[A-Z]{3}$", code):
                continue
            if not isinstance(r[4], str) or r[4] == "X":
                # Columns are shifted on these rows, so the values cannot be trusted.
                skipped_grounds.append((code, clean(r[1]), "row is garbled (columns shifted)"))
                continue
            pc = postcode(r[7])
            g = {
                "code": code,
                "name": clean(r[1]),
                "live": r[2] in (1, "1"),
                "area": clean(r[3]),
                "borough": clean(r[4]),
                "local_name": clean(r[5]),
                "postcode": pc,
                "address": address(r[6], pc),
                "phone": clean(r[8]),
                "maps": maps(r[9]),
                "w3w_access": w3w(r[10]),
                "w3w_entrance": w3w(r[11]),
                "parking_on": {"Yes": True, "No": False}.get(clean(r[12])),
                "parking_off": w3w(r[13]),
            }
            if g["local_name"] == g["name"]:
                g["local_name"] = ""
            if not g["address"] or not g["postcode"]:
                skipped_grounds.append((code, g["name"], "no usable street address and postcode"))
                continue
            grounds.append(g)
        else:
            name = clean(r[1])
            if name and name not in club_rows:
                pc = postcode(r[7])
                club_rows[name] = {
                    "name": name,
                    "area": clean(r[3]),
                    "local_name": clean(r[5]),
                    "postcode": pc,
                    "address": address(r[6], pc),
                    "phone": clean(r[8]),
                    "maps": maps(r[9]),
                    "w3w_access": w3w(r[10]),
                    "w3w_entrance": w3w(r[11]),
                    "parking_on": {"Yes": True, "No": False}.get(clean(r[12])),
                }

    by_addr = {addr_key(g["address"], g["postcode"]): g for g in grounds}
    if len(by_addr) != len(grounds):
        raise SystemExit("two grounds share an address and postcode")

    def club_key(name):
        k = name.split(",")[0].lower().replace("&", " and ")
        k = " ".join(re.sub(r"[^a-z0-9 ]", " ", k).split())
        while True:
            prev = k
            k = re.sub(r"(^| )(cricket and social club|cricket and sports club|cricket and bowling club|cricket club|sports club|sporting club|candsc|ccc|cc|cricket|club)$", "", k).strip()
            if k == prev or not k:
                return k.replace(" ", "")

    by_name = {}
    for g in grounds:
        by_name.setdefault(club_key(g["name"]), []).append(g)

    extra_grounds, links, unlinked = [], [], []
    for c in club_rows.values():
        if c["name"] in SKIP_CLUB_ROWS:
            unlinked.append((c["name"], SKIP_CLUB_ROWS[c["name"]]))
            continue
        g = None
        if c["address"] and c["postcode"]:
            g = by_addr.get(addr_key(c["address"], c["postcode"]))
            if g is None:
                same_pc = [x for x in grounds if x["postcode"] == c["postcode"]]
                if len(same_pc) == 1:
                    g = same_pc[0]
        if g is None:
            same_name = by_name.get(club_key(c["name"]), [])
            if len(same_name) == 1:
                g = same_name[0]
        if g is None and c["address"] and c["postcode"]:
            # A venue only listed in the club table, e.g. Rochdale's Redbrook.
            g = {"code": None, "name": c["name"], "live": None, "area": c["area"], "borough": "",
                 "local_name": c["local_name"], "postcode": c["postcode"], "address": c["address"],
                 "phone": c["phone"], "maps": c["maps"], "w3w_access": c["w3w_access"],
                 "w3w_entrance": c["w3w_entrance"], "parking_on": c["parking_on"], "parking_off": ""}
            extra_grounds.append(g)
            by_addr[addr_key(g["address"], g["postcode"])] = g
        if g is None:
            unlinked.append((c["name"], "no ground listed"))
            continue
        # The club table holds precise map pins for many venues.
        if c["maps"] and not g["maps"]:
            g["maps"] = c["maps"]
        links.append((c["name"], MATCH_NAME_OVERRIDES.get(c["name"], c["name"]), g, CLUB_NOTES.get(c["name"], "")))

    out = sys.stdout
    out.write(SCHEMA)
    out.write("\n-- Grounds from the league grounds list. A venue already saved with the same\n")
    out.write("-- address and postcode keeps its name, layouts and history and gains the new details.\n")
    out.write("INSERT INTO grounds(code,name,local_name,area,borough,address,postcode,phone,maps_url,w3w_access,w3w_entrance,parking_on_site,parking_off_site,in_league_use,source,layouts) VALUES\n")
    values = []
    for g in grounds + extra_grounds:
        values.append("(" + ",".join(sql(v) for v in [
            g["code"], g["name"], g["local_name"], g["area"], g["borough"], g["address"], g["postcode"],
            g["phone"], g["maps"], g["w3w_access"], g["w3w_entrance"], g["parking_on"], g["parking_off"],
            g["live"], SOURCE]) + ",'[]'::jsonb)")
    out.write(",\n".join(values))
    out.write("""
ON CONFLICT ((lower(regexp_replace(btrim(address),'\\s+',' ','g'))),postcode) DO UPDATE SET
 code=COALESCE(grounds.code,EXCLUDED.code),local_name=EXCLUDED.local_name,area=EXCLUDED.area,borough=EXCLUDED.borough,
 phone=EXCLUDED.phone,maps_url=EXCLUDED.maps_url,w3w_access=EXCLUDED.w3w_access,w3w_entrance=EXCLUDED.w3w_entrance,
 parking_on_site=EXCLUDED.parking_on_site,parking_off_site=EXCLUDED.parking_off_site,in_league_use=EXCLUDED.in_league_use;
""")
    out.write("\n-- Where each club plays, from the club table of the same spreadsheet.\n")
    out.write("INSERT INTO ground_club_import(club_label,match_name,ground_id,note) VALUES\n")
    values = []
    for label, match, g, note in links:
        lookup = f"(SELECT id FROM grounds WHERE postcode={sql(g['postcode'])} AND lower(regexp_replace(btrim(address),'\\s+',' ','g'))={sql(' '.join(g['address'].lower().split()))})"
        values.append(f"({sql(label)},{sql(match)},{lookup},{sql(note)})")
    out.write(",\n".join(values) + "\nON CONFLICT (club_label) DO NOTHING;\n")
    out.write(MATCH)
    sys.stderr.write(f"grounds {len(grounds)} + extra {len(extra_grounds)}; club links {len(links)}\n")
    for item in skipped_grounds:
        sys.stderr.write("skipped ground %s %s: %s\n" % item)
    for item in unlinked:
        sys.stderr.write("club row not linked %s: %s\n" % item)


SCHEMA = """-- League-wide grounds. Generated by tools/build_grounds_import.py from the
-- GMCL grounds spreadsheet; edit the generator rather than this file.
--
-- The junior grounds table becomes the single directory of physical venues so
-- that junior, senior and women's fixtures can share it. Junior layouts stay
-- optional: a ground with no confirmed layouts is treated as one game at a time.
ALTER TABLE junior_grounds RENAME TO grounds;
ALTER INDEX junior_grounds_pkey RENAME TO grounds_pkey;
ALTER INDEX junior_ground_location RENAME TO ground_location;
ALTER SEQUENCE junior_grounds_id_seq RENAME TO grounds_id_seq;
ALTER TABLE grounds ALTER COLUMN updated_by_admin_id DROP NOT NULL;
ALTER TABLE grounds
 ADD COLUMN code TEXT CHECK (code IS NULL OR code ~ '^[A-Z0-9]{2,8}$'),
 ADD COLUMN local_name TEXT NOT NULL DEFAULT '' CHECK (length(local_name) <= 200),
 ADD COLUMN area TEXT NOT NULL DEFAULT '' CHECK (length(area) <= 100),
 ADD COLUMN borough TEXT NOT NULL DEFAULT '' CHECK (length(borough) <= 100),
 ADD COLUMN phone TEXT NOT NULL DEFAULT '' CHECK (length(phone) <= 40),
 ADD COLUMN maps_url TEXT NOT NULL DEFAULT '' CHECK (maps_url = '' OR maps_url ~ '^https://'),
 ADD COLUMN w3w_access TEXT NOT NULL DEFAULT '' CHECK (w3w_access = '' OR w3w_access ~ '^https://'),
 ADD COLUMN w3w_entrance TEXT NOT NULL DEFAULT '' CHECK (w3w_entrance = '' OR w3w_entrance ~ '^https://'),
 ADD COLUMN parking_on_site BOOLEAN,
 ADD COLUMN parking_off_site TEXT NOT NULL DEFAULT '' CHECK (parking_off_site = '' OR parking_off_site ~ '^https://'),
 ADD COLUMN in_league_use BOOLEAN;
CREATE UNIQUE INDEX ground_code ON grounds(code) WHERE code IS NOT NULL;

-- Which clubs play at which grounds. A club can have several grounds and a
-- ground can be shared by several clubs.
CREATE TABLE club_grounds (
 club_id INTEGER NOT NULL REFERENCES clubs(id) ON DELETE CASCADE,
 ground_id BIGINT NOT NULL REFERENCES grounds(id) ON DELETE CASCADE,
 source TEXT NOT NULL DEFAULT '',
 created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
 PRIMARY KEY (club_id, ground_id)
);
CREATE INDEX club_grounds_ground ON club_grounds(ground_id);

-- Spreadsheet club rows waiting to be linked. Rows that match exactly one club
-- are linked automatically; the rest are shown on the Grounds page for review.
CREATE TABLE ground_club_import (
 id BIGSERIAL PRIMARY KEY,
 club_label TEXT NOT NULL UNIQUE,
 match_name TEXT NOT NULL,
 ground_id BIGINT NOT NULL REFERENCES grounds(id) ON DELETE CASCADE,
 note TEXT NOT NULL DEFAULT '',
 status TEXT NOT NULL DEFAULT 'unmatched' CHECK (status IN ('unmatched','ambiguous','matched','linked','dismissed')),
 club_id INTEGER REFERENCES clubs(id) ON DELETE SET NULL,
 candidate_club_ids INTEGER[] NOT NULL DEFAULT '{}',
 reviewed_by_admin_id INTEGER REFERENCES admin_users(id) ON DELETE SET NULL,
 updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

-- "Blackley CC, Lancs", "Blackley Cricket Club" and "Blackley" all become "blackley".
CREATE OR REPLACE FUNCTION ground_club_match_key(value TEXT) RETURNS TEXT AS $$
DECLARE k TEXT; prev TEXT;
BEGIN
 k := lower(split_part(COALESCE(value,''),',',1));
 k := replace(k,'&',' and ');
 k := btrim(regexp_replace(regexp_replace(k,'[^a-z0-9 ]',' ','g'),'\\s+',' ','g'));
 LOOP
  prev := k;
  k := btrim(regexp_replace(k,'(^| )(cricket and social club|cricket and sports club|cricket and bowling club|cricket club|sports club|sporting club|candsc|ccc|cc|cricket|club)$',''));
  EXIT WHEN k = prev OR k = '';
 END LOOP;
 RETURN replace(k,' ','');
END;
$$ LANGUAGE plpgsql IMMUTABLE;
"""

# Kept identical to junior.groundImportMatchSQL so "Check again" behaves the same.
MATCH = """
WITH found AS (
 SELECT i.id, COALESCE(array_agg(c.id ORDER BY c.id) FILTER (WHERE c.id IS NOT NULL),'{}') AS ids
 FROM ground_club_import i
 LEFT JOIN clubs c ON ground_club_match_key(c.name) <> '' AND ground_club_match_key(c.name) = ground_club_match_key(i.match_name)
 WHERE i.status IN ('unmatched','ambiguous')
 GROUP BY i.id
)
UPDATE ground_club_import i SET
 candidate_club_ids = found.ids,
 status = CASE cardinality(found.ids) WHEN 0 THEN 'unmatched' WHEN 1 THEN 'matched' ELSE 'ambiguous' END,
 club_id = CASE WHEN cardinality(found.ids) = 1 THEN found.ids[1] END,
 updated_at = now()
FROM found WHERE found.id = i.id;
INSERT INTO club_grounds(club_id,ground_id,source)
SELECT club_id,ground_id,'GMCL grounds list (matched by club name)' FROM ground_club_import
WHERE status = 'matched' AND club_id IS NOT NULL
ON CONFLICT DO NOTHING;
"""

if __name__ == "__main__":
    main(sys.argv[1])

# Junior club onboarding and registration workflow

When a club is invited to the Junior Portal for the first time in a season, it must complete and submit the league's designated registration form before accessing the rest of the portal.

## Staff setup

1. Open **Juniors → Official forms → Create official form** for the open junior season.
2. Tick **Use as season registration / onboarding form** (at most one per season; league review is enforced automatically).
3. Add any mix of standard questions, section headings, and structured sync fields:
   - **Club contacts** (`club_contacts`) — Junior Lead, Safeguarding Officer and age-group coaches.
   - **Home grounds** (`club_grounds`) — ground name, address, UK postcode and layout notes.
   - **Team entries** (`team_entries`) — up to ten teams with age group, requested grade, zone and grading notes.
4. Publish the form. Onboarding forms may be published with zero active clubs selected so clubs receive the form automatically as soon as they are invited.

## Self-service club registration (no need to add each Junior Lead)

Send clubs the public link **`/junior/register`** (also linked from the Junior Lead sign-in page and shown in full on **Juniors → Access requests**). A volunteer chooses their club from the list, or chooses **My club isn't listed** and types the new club's name, then enters their name and email.

- **Email already on record:** if the email matches the club's *current Junior Lead contact* in the open season, and the club has no portal login or other outstanding invitation, the invitation is emailed straight away. As on the captain page, the link only ever goes to the address on file. These appear under *Recently dealt with* as "Invited automatically".
- **Everyone else** (unknown email, a new club, or a club that already has a lead) waits in **Juniors → Access requests**; Junior Home shows the count. **Approve and send invitation** is one click:
  - for a new club it creates the club record (or staff can link the request to an existing club instead);
  - it sends the normal verified Junior Lead invitation, which assigns the season registration form, so the club lands on that form when they accept.
  - **Decline** sends nothing.
- The public page always shows the same "request received" wording, so nobody can use it to find out who a club's Junior Lead is. Sending the same request twice updates it instead of duplicating it. A typed "new" club name that already exists is matched to that club. If junior email is not set up, requests wait in the queue and approval explains why it cannot send.

## Invitation and club portal gate

- Sending a verified Junior Lead invitation from a club profile automatically assigns the open season's onboarding form if that club does not already have a non-superseded assignment for it.
- Accepting the invite redirects the club lead straight to the registration form. Until they submit it (`assigned` or `returned`), all other club portal pages redirect back to the form and writes to teams, contacts and badges are blocked in both the HTTP and service layers.
- Signing out remains available while gated. Staff **View as Club** preview shows an informational banner noting that the gate is active without redirecting staff.

## Submission, review and club sync

- Submitting the form takes the Junior Lead to an optional **contacts step** (`/junior/welcome`). They can add their Safeguarding Officer, coaches and other contacts one at a time, or choose **Skip for now — go to my club portal**. Contacts listed on the registration form itself are still added only when staff approve the registration.
- Submitting the form saves an immutable receipt and unlocks the club portal with an **Awaiting league review** banner and a **Season registration** summary card showing all saved answers.
- **Permanent junior teams** remain read-only for the club lead while registration is awaiting league review (`submitted`).
- Staff open **Review registration and sync club details** on the submission:
  - Preview the exact changes (activating season participation, creating/reusing contacts and dated roles without creating logins, optionally adding confirmed grounds to the saved grounds directory, and creating/reusing teams and league entries).
  - Approve atomically using the reviewed preview hash, writing an immutable `junior_registration_approvals` snapshot (and `junior_team_entry_approvals` when teams are present).
  - Or return the form with a reason, which re-engages the onboarding gate until the club resubmits.
- Once approved (`completed`), `/junior/teams` unlocks for club management in the open season, and replacement Junior Lead handover invitations do not re-lock an already-registered club.
- Republishing a new version (`v2`) of the onboarding form carries over clubs still in `assigned` or `returned` without re-locking clubs that have already submitted or completed registration.

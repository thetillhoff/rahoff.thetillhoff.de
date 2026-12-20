# TODO

## Move to Postgres (branch `feat/postgres`)

- Run `make test` once: the tests have not run yet (no Postgres was available to the agent). Fix what fails.
- Infra: add Postgres on k8s (CloudNativePG or a StatefulSet) in `~/code/infra/kubernetes/apps/hydra/rahoff/`, a Secret with `DATABASE_URL`, and drop the PVC from the deployment. Do not merge the branch before: the new image needs `DATABASE_URL` and a main build deploys at once.
- Cutover: start the last SQLite image once (it records `0008_normalize_layouts`), copy `rahoff.db` and `files/` from the PVC, run `rahoff import-sqlite` against the empty Postgres, check a ring page with its photos, then switch the deployment.
- After the cutover: delete `sqliteimport.go`, its test, the `import-sqlite` command and `modernc.org/sqlite`.
- Two replicas: move the passkey ceremonies (`ceremonies` in `webauthn.go`) and the failure counters (`ratelimit.go`) from memory into the database. Check the read-then-write spots (`pathFree`, block and page `position`) under concurrent requests: SQLite had one connection, Postgres has many.

## Go-live (needs the operator)

- Create the first invites. Switch off Netlify after the check.
- Check the Impressum and Datenschutz texts (legal check by the operator). They are pages now: the editor changes them in the browser.
- A fresh import creates no Impressum or Datenschutz page: migration 0010 seeds them only on a site with pages. Add them to the import if a rebuild is planned.
- First deploy of the layouts: the startup step `normalizeLayouts` rewrites the blocks of every werk and category. It ran on local data only. After the deploy, open a ring, "Schmuck" and "Ringe" and check the text and the photos. Blocks that did not fit are in the trash.

## Open questions


- Alert when the Cloudflare ranges in `server/upstream.go` differ from the published list (a weekly CI check)?
- Before the move to `rahoff-web.de`: accept two origins, or send everyone a new invite.

## Known gaps

- The automatic save after a new sign-in can overwrite a change that a second editor made in between.
- The old site has a pendant "Silberscheibe Germania" and an intro text for the rings that the import does not include. Photos and texts are in `~/Pictures/germania-ring/` (`texte.md`). In edit mode: a new page under "Anhänger" (hidden until made visible) and a text on "Ringe".
- The edit mode ran only in emulated phone and tablet browsers (320-1180 px, touch): no overflow and no script error. Real devices are not tested.
- Small tap targets in edit mode: the "Seiten anzeigen" tab (28 px wide), the breadcrumb links (30 px high), the footer links (38 px). axe `label-content-name-mismatch` on edit pages (4-7 nodes).

- `server/e2e/edit.js` fails at step 4 on imported data: the piece `/schmuck/ringe/eichenstein` has a fixed layout with no block moves. Use a free-layout page. Later steps are unchecked since then.
- Check the Admin menu on the editor's Firefox on iOS: the fix in `edit/admin.js` (no close on `focusout` without a target) is a guess that no browser here reproduced. If taps still fail, test the real device.
- `frontend-verify` ran on the visitor pages, "Benutzer" and "Mein Konto" only. Run it on the edit pages and the other tool pages with a login (`--storage-state`).
- Upload the original photos: the imported photos are about 450 px wide, which is too small for a banner.
- The browser test (`server/e2e/edit.js`) does not cover crop, move dialog, force unlock and trash restore.
- The Besucher numbers count unique visitors only for the last 90 days: the hash is deleted after that.

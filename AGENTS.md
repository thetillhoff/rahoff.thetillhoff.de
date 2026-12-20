# rahoff website - agent instructions

Showcase site for a hobby artist and goldsmith. He edits all content live in the browser. Visitor and editor text is German. Code and docs are English.

## Stack

- One Go binary, flat `package main` in `server/`. `pgx` (stdlib driver, pure Go, no cgo) on Postgres. Distroless image, user 65532, port 80.
- `CGO_ENABLED=0` everywhere, and build tag `nodynamic` for every `go` command: the WebP library then uses its pure Go code and never a system libwebp. A dependency that needs cgo is not allowed.
- Edit mode is plain JavaScript with a JSON API. No Node build step, no htmx.
- Pattern source: `~/code/wedding-website` (Dockerfile, CI, Flux image automation).

## Run

```sh
make test   # go vet + go test
make up     # build image, run at http://localhost:8080
make down
```

- `make up` starts a Postgres container next to the app. `make test` starts a throwaway Postgres and runs the tests on it. The tests read `TEST_DATABASE_URL` and give each test its own schema (`testDatabaseURL`).
- The image embeds the templates and assets. After a template or CSS change, run `make down && make up`.
- Create an invite: `docker exec rahoff /rahoff invite <name>` (local) or `make invite NAME=<name>` (cluster).

## Database

- Postgres holds everything, also the photo bytes (`files.data`). `DATABASE_URL` is required. The migrations run under an advisory lock at start (`migrate`).
- A photo has one `files` row per width (width 0 is the source). The rows go with the photo (`ON DELETE CASCADE`): the trash sweep needs no file step.
- One replica for now. Not yet shared between replicas: the passkey ceremonies (`ceremonies`) and the failure counters (`counter`) live in memory.
- `DATA_DIR` is optional. When `DATA_DIR/rahoff.db` exists at start and Postgres is empty, `migrateFromSQLite` copies it (rows, ids, photo files from `DATA_DIR/files`) and renames it to `rahoff.db.migrated`. The SQLite release before must have run once on that file. The code stays until the move is done (`TODO.md`).

## Deployment

- CI builds on every push to `main` and tags the image with the plain run number.
- Manifests: `~/code/infra/kubernetes/apps/hydra/rahoff/`. Flux image automation commits tag bumps there.
- Passkeys are bound to the domain in `ORIGIN`. After a domain change, every user needs a new invite.

## Rules

- Fixed routes and template names are English (`/login`, `/invite`, `/edit/...`), only the text is German. The address of a page is its path of titles as entered (`/schmuck/ringe/eichenstein`), unique per level (`pages.path`, kept by `repath`). The first segment must not be a fixed route (`reservedTopSlugs` in `pages.go`: add a new top-level route there). An old address, also with an id, gives 404, with no redirect.
- The content security policy forbids inline script and inline style. A value that varies per block (grid columns, alignment) comes from a class such as `grid--d3`, never from `style=`.
- Every change of a page passes `requireLock` (a lock belongs to one login session). Every request that changes state passes `sameSiteOnly`. Tree changes also pass `checkSubtreeFree`.
- Static files are served at `/static/<hash>/...` (`assetVersion`, template function `static`). Cloudflare keeps assets for hours whatever the origin sends, so an unversioned address pairs a new page with an old style: the gallery then shows as a plain list. A script reaches its siblings with relative imports or `import.meta.url`, never with `/static/...`.
- Public photos are cached for one day, not as `immutable`: a CDN keeps a photo of a hidden page for that long. The origin answers 404 at once.
- Impressum and Datenschutz are ordinary free-layout pages (`/impressum`, `/datenschutz`, moved in from the old SQLite data; a fresh database has none). `footerPaths` in `site.go` moves them from the main menu to the footer and keeps them out of the start page grid. The editor changes their text like any page. A hidden or deleted one leaves the footer.
- A new page starts hidden. A hidden page hides its subpages.
- A page has a layout (`pages.layout`): `werk` (fixed blocks: photos, execution, description), `category` (fixed: text and the grid of subpages) or `free` (blocks in any order). Only the start page and categories take subpages. The API refuses to add, move or remove blocks of a fixed layout (`requireFreeLayout`), so every werk and category looks the same.
- The main menu is a `popover` panel with a "Menü" button below 44rem and a plain row above it (CSS only, no script: the content security policy forbids inline script). In the header, the logo takes the free space, so "Menü" and "Admin" sit together on the right. Above 44rem the menu fills the space between logo and Admin and wraps inside it. The Admin list hangs from the header row (`edit.css`), not from its button. A browser without `popover` support (before Safari 17) gets the plain row at every width (`@supports not selector(:popover-open)`).
- The start page shows its content in a centered column with left-aligned text (`main.start`, CSS only). A top-level page can have one emoji before its name in the main menu (`pages.icon`), never on the page itself.
- A visible page without content shows "Hier gibt es bisher noch keine Inhalte..." under the heading (`BlockView.Filled`). Edit mode hides it.
- A new route needs a login or an entry in `publicRoutes` (`routes_test.go`). Every account action passes `confirmed` (a passkey prompt bound to session, action and target).
- Input errors of the store are `ErrInvalid` (`invalid(...)`): the API answers them with 400, everything else with 500.
- The visitor page separates views (one page call), visits (views of one visitor hash with no pause above 30 minutes, `visitGap`) and visitors (distinct hashes). Day buckets use the Europe/Berlin day. Computed in Go (`countViews`) from the views of the period, not in SQL.
- Server-side views are counted only for public pages and not for logged-in users. The IP address is never stored.
- Text for visitors and editors is German, code and docs are English.

## Decisions

Each line: what, why, and what would reopen it. The design and plan documents are machine-local (`~/.claude/plans/rahoff-design.md`); this list is the durable record.

- One Go program on `hydra`, not Cloudflare Workers: few dependencies, low maintenance, the cluster exists. Reopen if the cluster goes away.
- Passkey login through one-time invite links, no password and no mail setup: two users. Reopen if more than a few users need access.
- Every user can manage every other user, with no roles (a reset link goes to the acting user): two trusted users. Reopen if a person who is not fully trusted gets access.
- Account changes go to the server log (`audit`), without a table: enough to see who did what. The CLI prints to the operator only. Reopen if the record must outlive the pod log.
- A session ends after 24 hours without use and 30 days after sign-in (NIST SP 800-63B-4, AAL1).
- The invite token follows `#` in the link and travels only in a request body. Never put it in a path, query or log line.
- Account rules follow the auth guide of the `microservice-architecture` skill.
- A public (https) origin accepts only requests whose last `X-Forwarded-For` entry is a Cloudflare address (`upstream.go`), so `CF-Connecting-IP` is trustworthy. The list of ranges is copied by hand: if visitors of one region get 403, compare it with cloudflare.com/ips. Reopen if the site leaves Cloudflare.
- Fixed layouts for werke and categories, free layout on request: the editor cannot break the look of a page, and all pages of one kind feel the same. Reopen if he needs a different arrangement of a werk.
- A page address is its path of titles, stored in `pages.path` with a unique index, not the page id: readable links, and the path itself proves that a name is unique per level. Cost: a rename or move rewrites the paths of the subtree, and old links break. Reopen if links must survive renames.
- Logged in means edit mode: there is no toggle. Every page a logged-in user opens takes its lock; a page that another person holds opens read-only with a notice (retry or take over). The top bar holds only the Admin menu (tools, account, logout); the page bar holds only what belongs to the page. The save state shows on the card that holds the field (`data-save`: yellow until saved, green for 5 s, an error message at the card top). The editor uses Firefox on iOS, which is WebKit: Chromium emulation does not show its focus and tap behaviour. To see the site as a visitor, log out or use a private window. Reopen if editors need a visitor preview.
- Changes save live, no publish step: simplest for a non-technical editor. Reopen if he wants to try a rearrangement and discard it.
- Deleted pages, blocks and photos stay 30 days in the trash: he can undo a mistake himself, a backup restore needs the operator.
- Text is stored as allowlisted HTML (`sanitize.go`). The editor is a text field with the HTML, buttons that put tags around the selection, and a live preview (`richtext.js`; its tag list must match `allowedTags`). A visual editor (`execCommand`) added paragraphs around list items and was dropped. Reopen if the editor cannot work with tags.
- Inquiries are a `mailto:` link: no mail setup and no stored form data. Write the link plainly. Cloudflare email protection stays on: it rewrites the address, and its decode script is same-origin, so the content security policy allows it. Do not add `email_off` or encode the address.
- Own server-side statistics, not Umami: Umami drops bots, and the visitor country comes from the Cloudflare header (the host runs through the Cloudflare proxy).
- Passkeys require user verification: it worked with the same password manager on `manga-scraper`. Reopen if a device cannot sign in.
- Local drafts belong to one sign-in and are removed with it: nothing typed stays behind on a shared device. Reopen if a crash loses work that matters.
- Limits (`ratelimit.go`): refused attempts per address and user, and per address with room for each signed-in user. Never block a user everywhere: before the signature is checked the user is only claimed, so anyone could lock them out.

## Vendored JavaScript

Versions are pinned here because Renovate does not see them.

| Library | Version | File |
| ------- | ------- | ---- |
| SortableJS | 1.15.7 | `server/web/static/vendor/sortable.min.js` |
| Cropper.js | 1.7.0 | `server/web/static/vendor/cropper.min.js`, `cropper.min.css` |

## Browser tests

`server/e2e/edit.js` (edit mode), `server/e2e/users.js` (actions on users) and `server/e2e/account.js` (account page, discard) use a virtual passkey. They are not part of `go test`. `users.js` and `account.js` need an empty database.

1. Start a fresh Postgres database (`make up`, or `docker run postgres`), start the binary with `DATABASE_URL` and with `ORIGIN=http://localhost:8099`, and create an invite: `rahoff invite <name>`.
2. Run the script in the Playwright image (skill `playwright-bazzite`) with `INVITE_URL` set and the photo folder mounted at `/photos/Trauer`.
3. Use a fresh database for each run: the script changes content.

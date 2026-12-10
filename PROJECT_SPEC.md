# Restaurant Inventory Management Application — Project Specification

**Status:** Living project brief, not a claim that features already exist.  
**Audience:** Developer and AI coding assistant (OpenCode).  
**Primary goal:** Build a reliable, tablet-friendly restaurant inventory system that is useful in daily operations and serves as a hands-on learning project for Go, TypeScript, PostgreSQL, authentication, Docker, and AWS deployment.

## 1. Confirmed context and constraints

- The application is for a real restaurant operated by the developer's family; waiters will also use it.
- The main client device will be a **shared tablet at the restaurant**.
- The employee interface is Hungarian: a stock count is a **stand**, roles are displayed as **Admin / Manager / Pincér**, and business dates use `2026.12.07. Hétfő`. CSV headers and JSON keys remain English.
- **Every employee needs an individual account**; shared generic employee accounts are not acceptable.
- Inventory measurements/stock entries must be attributable to the authenticated employee.
- The application will **not be hosted on-premises**. The intended learning/deployment direction is **Docker and AWS**.
- The intended technology stack is **Go backend, PostgreSQL, TypeScript frontend**, and **Keycloak** for identity management (proposed architecture, not necessarily implemented).
- The user wants to learn implementation and deployment, not merely receive a large AI-generated codebase they cannot understand.
- Access is expected primarily from the restaurant tablet; access from elsewhere is not a current requirement.

## 2. Goals

1. Replace or simplify manual restaurant inventory recording with an intuitive digital workflow.
2. Allow staff to record stock counts or measurements quickly on a shared touch device.
3. Record **who** made each entry and **when**.
4. Separate permissions for owners/managers and waiters.
5. Make it possible to review inventory and export records (exact export format TBD).
6. Operate reliably enough for daily restaurant use, with backups and a recovery plan.
7. Provide a realistic learning path through API design, SQL, auth, containerization, cloud deployment, and maintenance.

## 3. Open product questions — do not invent answers

Clarify these before implementing domain-specific workflows:

- What exactly is inventoried (drinks, ingredients, bottles, kegs, other items)?
- What does a **measurement** mean for each product (whole units, partial bottles, milliliters, weight, percentage, etc.)?
- How are products organized (category, storage location, bar, cellar, shelf)?
- Is inventory captured per shift, daily, weekly, monthly, or on demand?
- Can a waiter edit their own submissions? Can managers correct past records? Must corrections retain history?
- Is the desired output a current-stock view, periodic inventory snapshots, consumption calculations, purchasing reports, CSV/Excel exports, or some combination?
- Are there existing spreadsheets or paper forms that should define the data model and tablet UI?
- What tablet OS/browser and screen size will be used?
- Approximate number of employees and concurrent sessions?
- Does the restaurant require offline entry during internet outages, or is an explicit unavailable-state acceptable for v1?
- Who will operate backups, user onboarding, and cloud billing?

**Do not silently choose business rules.** Ask concise, focused questions when a decision affects data correctness.

## 4. Suggested MVP scope (proposal, not finalized requirements)

### Core
- Employee sign-in/sign-out and a highly visible **Switch user** action.
- Product catalog with name, category, unit of measure, and active/inactive status.
- Touch-friendly inventory entry: select item, enter quantity/measurement, submit.
- Server-generated entry timestamp and server-derived authenticated user ID.
- Inventory history showing item, value, employee, and time.
- Admin interface for product management and reviewing entries.
- Role-aware access controls enforced in the backend.
- Basic export of inventory records (CSV and JSON are confirmed first formats; see the export rules in section 8).

### Not necessarily MVP
- Advanced analytics, forecasts, purchasing automation, multi-location support, barcode scanning, notifications, and offline sync.
- Custom PIN-based login. Standard Keycloak login is the initial default; a short PIN alone should not be treated as strong authentication.

## 5. User roles and authorization

Proposed initial roles:

| Role | Proposed abilities |
| --- | --- |
| Admin / owner | Manage products, manage or disable employees (via Keycloak admin workflow), review all records, export, correct records with audit history |
| Waiter | Sign in, view relevant products, create inventory measurements, review their submissions as permitted |
| Manager (optional) | Review/correct entries and access reports without full identity administration |

These permissions are **proposals** and must be confirmed. Always enforce authorization in Go; hiding UI buttons is insufficient. Distinguish `401 Unauthorized` (not authenticated) from `403 Forbidden` (authenticated but lacking permission).

## 6. Architecture

```text
Shared restaurant tablet (TypeScript web app / PWA candidate)
              |
              | HTTPS
              v
      Caddy reverse proxy
         |          |
         v          v
      Go API     Keycloak (OIDC)
         |          |
         v          v
   App PostgreSQL  Keycloak database/schema
```

**Initial deployment proposal:** One AWS EC2 instance running Docker Compose. This minimizes infrastructure complexity for learning. For production, choose a server size based on measured Keycloak/DB memory requirements; one instance is a single point of failure and needs a tested recovery plan.

- **Go:** REST API, validation, business rules, audit metadata, authorization, DB access.
- **PostgreSQL:** Product and inventory data; migrations under version control.
- **TypeScript:** Responsive, touch-first frontend optimized for a shared tablet. Exact framework TBD; do not assume React/Vue without discussing trade-offs.
- **Keycloak:** Individual identities, credentials, login, logout, roles, optional MFA.
- **Caddy:** HTTPS termination, reverse proxy, frontend asset serving.
- **Docker Compose:** Local integration environment and first cloud deployment.
- **AWS EC2:** Initial non-local host; future managed services only if justified.

Keycloak may use its own PostgreSQL database (prefer separate database and credentials from the app). Do not expose PostgreSQL publicly.

## 7. Authentication and shared-tablet behavior

> **Current implementation (2026-11-21):** identity is an argon2id password (19 MiB, t=2, p=1) plus a server-side session cookie, not Keycloak. This is deliberate and temporary so authorization can be settled before the inventory domain. Session tokens are 32 random bytes; only their SHA-256 hash is stored. Expiry slides on activity at 30 minutes idle with a 12 hour absolute cap, both configurable. Sign-in failures are throttled in memory per client address and username (4 failures per 5 minutes); an admin-only **Unlock sign-in** page clears a username's failures so a waiter does not have to wait out the window. The rules below still apply in spirit: never trust a client-supplied user ID, derive it from the verified session, and keep authorization in Go. Keycloak/OIDC remains the target architecture; `internal/auth` is the seam where it will plug in.

- Use OpenID Connect Authorization Code Flow with PKCE for a browser-based frontend.
- The frontend authenticates with Keycloak; API calls carry access tokens where appropriate.
- The Go API validates access tokens: cryptographic signature against trusted JWKS, issuer, expiration, audience, and any relevant authorized-party/role claims.
- **Do not confuse ID tokens with API access tokens.**
- Never trust a client-provided `recorded_by` field. Derive it from the verified token's stable subject (`sub`).
- Provide an obvious **Log out / Switch user** action, clearing local application state and ending the Keycloak session as appropriate.
- Avoid exposing the previous employee's data after switching users; reset cached views and browser history-sensitive state where feasible.
- Use short, practical idle timeouts for a shared device, balanced against usability; exact values TBD.
- Never put client secrets in browser-delivered code. Do not store access tokens in persistent browser storage without a carefully justified design.
- Protect administrative operations with stronger controls than basic waiter operations.
- Keycloak handles authentication; Go is the final authority for application permissions.

## 8. Proposed data model — illustrative, not final

> **Implemented so far (2026-12-08):** `users`, `sessions`, `products`, `stock_counts`, and `stock_count_lines` (`sql/schema`). The currency/product UI is server-rendered; the inventory-entry entities below remain proposals being implemented.
>
> **Confirmed product rules (2026-12-08):** A product has exactly one unit, `piece` (whole numbers) or `liter` (decimals). Admins may change a product's unit and may delete a product entirely; managers can edit the other fields and deactivate products but cannot change units or delete. A product's unit and initial stock are locked once it appears in a submitted stock count, and a product with any count line cannot be deleted. Prices are whole currency units with no decimals. `price_per_unit` is snapshotted onto each inventory line so changing a price never rewrites historical sums. Current stock is derived from the last submitted closing stock; the first opening comes from an admin-entered `initial_stock`. Opening, current stock, units sold, and sum are computed, not stored. A shift is a 2-day handover period; waiters enter inbound, closing, the business date, and waiter names, while the submission timestamp and logged-in user are recorded server-side. Retrospective edits require the current user's password again and go to a separate correction log.
>
> **Confirmed stock-count rules (2026-12-08):** One waiter enters each count; counts are not shared documents. Each waiter has at most one open draft, enforced by a partial unique index. Only the creator or an admin/manager may edit or discard a draft. Waiter names are a single free-text field naming who worked the 2-day period. Skipping a product (leaving inbound, sold, and closing blank) is allowed and leaves its previous closing as current stock. Entry follows `opening + inbound - sold = closing`: inbound blank counts as 0; with only inbound, sold is 0 and closing is calculated; with only sold or only closing, the other value is calculated; when both sold and closing are entered they must match exactly, and a mismatch blocks saving and submitting until corrected, offering machine-generated suggestions for closing (from sold) and sold (from closing). Both `.` and `,` are accepted as decimal separators. A negative sold value is allowed but requires a second confirmation before submission, which also covers closing stock greater than opening plus inbound. Prices are snapshotted onto every line inside the submission transaction. Drafts never affect the opening chain.
>
> **Confirmed business-date rules (2026-12-10):** A submitted business date must be strictly later than the last submitted count's date; an equal date is a duplicate and is rejected. It may not be later than tomorrow, using the server's local calendar (deployments must set `TZ=Europe/Budapest`). The rule is enforced at submission only, so drafts stay editable, and concurrent submissions are serialized with a transaction-scoped advisory lock. The opening chain is ordered by `business_date`, which keeps it unambiguous and lets a correction of an earlier closing flow into all later counts automatically.
>
> **Confirmed correction rules (2026-12-10):** Any signed-in employee may correct any submitted count. Waiters may change quantities only; admins and managers may also move the business date within its neighbours (strictly after the previous count and before the next, never duplicating a date, and no later than tomorrow) and edit the waiter names. Every correction requires the signed-in employee's own password again, with failures throttled like sign-in. Corrections update only the lines already belonging to the count, keep their frozen price snapshots, and append one immutable row to `stock_count_corrections` recording who, when, the optional reason, and the old and new values. Rows are never updated or deleted; correcting a correction adds another row. The count page lists its correction history.
>
> **Confirmed export rules (2026-12-10):** Admins and managers can export one submitted count as CSV or JSON (Excel `.xlsx` is deferred). Only individual counts are exportable; there is no bulk or history export. Routes are `/counts/{id}/export.csv` and `/counts/{id}/export.json`; waiters and other roles receive `403`, drafts cannot be exported (`409`), and unknown counts return `404`. Exports are read-only and are not audited. They carry the derived values shown on the count page (opening, inbound, sold, closing, price, line sum, count total) rather than recomputing them differently, so an export always agrees with the screen. CSV is one row per recorded product, ordered by product name; untouched measurements are empty in CSV and `null` in JSON, never `0`. CSV is UTF-8 with a BOM so Excel opens Hungarian names correctly, text values that begin with `=`, `+`, `-`, `@`, tab, or carriage return are prefixed with `'` to prevent spreadsheet formula injection, and decimals stay dot-separated. JSON is the count object with its `lines[]` and the full correction log. Filenames are dated, e.g. `stock-count-2026-12-07.csv`.

On submission, the count records every product on its entry list, even if all rows were left untouched. In **View**, untouched products show their opening and snapshotted price, with blank inbound, sold, closing, and sum. They do not change totals or the next opening. An explicit closing of zero is a measurement. Older submissions keep the product list that was actually recorded.

Possible entities:

- `products`: id, name, category_id, unit, active, created_at, updated_at.
- `categories`: id, name.
- `inventory_sessions` (optional): id, started_at, closed_at, status, created_by.
- `inventory_entries`: id, product_id, session_id (nullable if not needed), measured_quantity (NUMERIC), unit, recorded_by_subject, recorded_at, note.
- `inventory_entry_corrections` or append-only events: preserve who corrected what, when, and why rather than silently overwriting history.

Use UUIDs or another consistent identifier strategy. Prefer PostgreSQL `NUMERIC` for fractional stock measurements where decimal accuracy matters. Store timestamps as `TIMESTAMPTZ` in UTC and render in the restaurant's local timezone. Confirm measurement units and snapshot semantics **before writing migrations**.

**Audit principle:** A record should be traceable to the Keycloak user ID, and ideally preserve a display-name snapshot or resolve names for reporting. Do not assume usernames never change.

## 9. API design principles

Possible endpoints (examples only; adjust to the real workflow):

```text
GET    /healthz
GET    /api/me
GET    /api/products
POST   /api/products                 [admin]
PATCH  /api/products/{id}           [admin]
POST   /api/inventory-entries       [waiter/admin]
GET    /api/inventory-entries       [authorized roles]
GET    /api/inventory-entries/export [admin/manager]
```

- Prefer explicit request/response types and consistent JSON error responses.
- Validate input server-side, including units, ranges, and required fields.
- Use request-scoped contexts and database timeouts.
- Keep handlers thin; put domain rules in services when complexity justifies it.
- Use parameterized SQL and migrations. `database/sql` with `github.com/jackc/pgx/v5/stdlib` is a suitable starting point; `sql.DB` already pools connections.
- If the existing code uses sqlc, preserve it rather than adding a competing query abstraction. This project has adopted sqlc: schema changes go through goose in `sql/schema`, every query lives in `sql/queries`, and generated code lives in `internal/db` (committed). Run `sqlc generate` after changing either directory.
- Add pagination/filtering for history once necessary.
- Protect state-changing requests against replay/duplicate taps where appropriate.

## 10. Frontend UX principles

- Tablet-first, large tap targets, clear typography, simple navigation.
- Minimize steps to record measurements; avoid unnecessary text entry.
- Make the current signed-in employee clearly visible at all times.
- Always show clear save confirmation and recoverable validation errors.
- Avoid accidental duplicate submissions and destructive actions.
- Provide loading, network-error, and expired-session states.
- Optimize for staff who may be busy and unfamiliar with technical interfaces.
- Consider installable PWA behavior for a home-screen icon, but do not promise offline functionality without designing synchronization and conflict handling.

## 11. Configuration and secrets

- Use environment variables for configuration (`DATABASE_URL`, server port, Keycloak issuer/audience, etc.).
- For local development, `github.com/joho/godotenv` is acceptable; `os.Getenv` only reads variables already present in the process environment.
- Validate required settings at startup and return informative errors.
- Do not commit `.env`, passwords, access tokens, private keys, or production credentials.
- Commit a sanitized `.env.example` documenting required variables.
- In production, inject configuration through the deployment environment/secrets mechanism rather than depending on a checked-in `.env` file.

## 12. Local development and deployment phases

### Phase A — Domain and backend
1. Inspect the current repository and identify what already exists.
2. Confirm inventory units, workflows, and roles.
3. Implement migrations and PostgreSQL connectivity.
4. Implement product and inventory endpoints with tests.

### Phase B — Identity
1. Add Keycloak to local Docker Compose.
2. Create a development realm and public frontend client; configure an API audience.
3. Integrate OIDC in the frontend and access-token verification in Go.
4. Test employee switching, token expiry, invalid tokens, and role enforcement.

### Phase C — Tablet UI
1. Implement login and main inventory flow.
2. Add history, corrections (if approved), and export.
3. Test on the actual tablet and with nontechnical users.

### Phase D — Containers and cloud
1. Build a multistage Go Dockerfile and frontend production build.
2. Add health checks, volumes, and least-privilege container settings.
3. Deploy with Docker Compose to AWS EC2.
4. Configure DNS, HTTPS through Caddy, security groups, and a restricted access strategy (e.g. VPN; do not assume a fixed restaurant IP).
5. Set up automated off-instance encrypted backups and test restoration.
6. Add monitoring, alerting, updates, and a rollback procedure.

### Phase E — Production readiness
- Verify backups, account disablement, tablet logout, HTTPS, permissions, error handling, and recovery from network/server outages.
- Document operating procedures and expected AWS costs.
- Decide explicitly whether offline entry is required before daily reliance.

## 13. Testing expectations

- Go unit tests for validation and business rules.
- Integration tests for DB operations against a test PostgreSQL instance.
- Auth tests for missing/expired/invalid tokens, wrong audience, and insufficient roles.
- Multi-user tests ensuring no user can impersonate another via request fields.
- Frontend tests for basic entry flow, loading/errors, and user switching.
- Manual tablet usability testing with real restaurant workflows.
- Restore a backup into a clean environment at least once before production.

## 14. Security and reliability baseline

- HTTPS only in production; use secure Keycloak issuer URLs and correct reverse-proxy configuration.
- Restrict access to the application where feasible (VPN/device-based access is worth considering); still require individual user authentication.
- Never expose database ports or privileged admin endpoints publicly.
- Use least-privilege DB users and separate development/production secrets.
- Keep Docker images, Keycloak, Go dependencies, and the OS patched.
- Back up both **application data and Keycloak identity/configuration data**.
- Avoid logging credentials, full bearer tokens, or sensitive customer/staff data.
- Plan for internet downtime: either display a clear unavailable state or explicitly design offline synchronization later.
- Treat production deployment as more than `docker compose up`: verify persistence, monitoring, restoration, and access controls.

## 15. How OpenCode should collaborate

The developer is learning. Prefer **small, understandable, reviewable changes** over broad autonomous rewrites.

- Start by inspecting actual files, dependencies, and existing architecture; do not assume this specification reflects implemented code.
- Explain the *why* behind architectural choices and introduce unfamiliar concepts briefly.
- Reuse existing conventions and libraries when sensible.
- Present a short plan before significant changes; ask before changing frameworks, authentication strategy, schema semantics, or deployment architecture.
- When implementing, modify only relevant files, show what changed, and describe how to run/test it.
- Do not introduce elaborate abstractions, unnecessary dependencies, microservices, or Kubernetes.
- Never invent restaurant business requirements; distinguish confirmed facts from recommendations.
- Prefer Go's standard library where practical, but use established libraries for hard problems (OIDC, PostgreSQL driver, `.env` parsing).
- Flag security-sensitive changes and include appropriate tests.
- Do not deploy to AWS, create billable resources, or modify production data without explicit approval.
- Preserve the developer's ability to learn: answer conceptual questions directly and avoid dumping full solutions when the developer requests guidance only.

## 16. Definition of done for an initial release

A first release is ready only when restaurant staff can individually sign in on the shared tablet, reliably enter and review agreed inventory measurements, and have entries accurately attributed to their accounts; admins can manage the relevant catalog and review records; permissions are enforced server-side; the application is available over HTTPS on the intended infrastructure; and backup/recovery and shared-device logout have been tested.

---

**Document maintenance:** Update this file whenever a business rule or major architectural decision is confirmed. Mark proposals as confirmed only after the developer approves them.

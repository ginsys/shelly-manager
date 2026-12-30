# Frontend Review: Shelly Manager Web Application

**Measured:** 2026-11-19 at commit 13e3038 (`main`); all of section 3 was re-measured at commit 0648bab. This file holds no count of API functions, pages, components or tests: those move with every pull request, so you run the command (section 1 for API coverage, section 2 for the rest) and read the number from it.
**Status:** Every routed page can be reached by clicking from the top bar (section 3).
**Next review:** when a frontend issue from "Open work" merges, or by re-running the commands in this file

A number you quote comes from a command in this file, run at the commit you name. Re-run the command
before you quote a number. Change the date and commit in this header when you refresh the findings in the file.
Tool: ripgrep (`rg` 15.2.0). On this project's host `grep` may be another program; use `rg`.

Preview captures: [registry-backed export](images/registry-export-preview.png)
and [SMA browser import](images/sma-import-preview.png).

---

## 1. API coverage

**Definition.** A function is *defined* when `ui/src/api/*.ts` (tests excluded) has an `export function`
or `export async function` for it. It is *referenced* when its name appears in code (not on a
comment-only line) in another non-test file under `ui/src`. "Referenced" is not "called on a live
path": a match can be an import that is never run, or a same-named local function. A function that is
used only inside its own module counts as unreferenced. A line is skipped as a comment when its first
characters are `//`, `*`, `/*` or `<!--`: code after a `/* ... */` on the same line is missed, and a
bare name inside a multi-line comment whose lines do not start with `*` is counted. A hidden file, and a
file that a `.gitignore` excludes (a `coverage/` directory, a `*.log`), is not read: `rg` skips both, and
the script asks git for its file list. Some exported functions are helpers and not
HTTP calls (`isAbortError`, `toSaveError`, `assertNever`, `computeDailyAggregates`,
`parseMetricsWsMessage`, `isDashboardMessage`).

**The test.** `ui/src/__tests__/api-coverage.test.ts` runs in `make test-ci` and in the CI vitest job. It
measures the tree with `ui/scripts/api-coverage/measure.mjs` (Node only, no `rg`) and compares no figure
with this file. It keeps one fact: the functions with no UI caller equal the short `NO_UI_CALLER` list in
the test, by name, so wiring a function or orphaning one is a visible edit. The four controls below are
test cases. The measurement is the command below, rewritten without `rg`: the two print the same table on
this tree (checked at commit 3b1374d). The command stays here as the definition for a reader without Node.

**The current table.** Run `node ui/scripts/api-coverage/cli.mjs` from the repository root. It prints one
line per module under `ui/src/api` (functions, referenced, and the names with no caller), then a TOTAL
line. The table is not committed here.

**Command** (run from the repository root; save it as a script, it is `bash`):

```bash
cd "${REPO:-.}" || exit 1
api=ui/src/api; src=ui/src
notest=(--glob '!**/*.test.ts' --glob '!**/*.spec.ts' --glob '!**/__tests__/**' --glob '!**/test/**')
comment='^[^:]+:[0-9]+:[[:space:]]*(//|\*|/\*|<!--)'
total=0; used=0
for f in $(rg -l '^export (async )?function ' "${notest[@]}" "$api" | sort); do
  fn=0; fu=0; unused=()
  for name in $(rg -o --no-filename '^export (async )?function \w+' "$f" | awk '{print $NF}'); do
    fn=$((fn + 1))
    if rg -nw "$name" "${notest[@]}" --glob "!$f" "$src" | rg -qv "$comment"; then
      fu=$((fu + 1)); else unused+=("$name"); fi
  done
  printf '%s\t%d\t%d\t%s\n' "$(basename "$f")" "$fn" "$fu" "${unused[*]:-}"
  total=$((total + fn)); used=$((used + fu))
done
printf 'TOTAL\t%d\t%d\n' "$total" "$used"
```

**Controls.** The count is trusted only if these hold. Each was checked at this commit:

- `bulkDriftDetectEnhanced` (used by `components/bulk/BulkOperationsDialog.vue`) counts as referenced.
- `rotateAdminKey` (used by `pages/AdminSettingsPage.vue`) counts as referenced.
- `getBackupResult` (named only in its own module and in a test) counts as unreferenced.
- A fixture tree with a name that appears only in a `//` line, a name only in a `/* */` line, a name only
  in a `*` line, a name only in a `<!--` line, a name only in test files, a name only in its own module
  and a name only as the start of a longer name reports all seven as unreferenced and the used names
  (plain and `async`) as referenced.

This measures what the UI uses, not what the backend offers. It does not count backend routes.
ginsys/shelly-manager#84 asked for the UI side. The February 2026 audit in that issue (48 of 108
functions, 44%) is out of date: it predates the work listed in section 6.

---

## 2. Stack and structure

Versions are the ranges declared in `ui/package.json`, not the installed ones.

| Technology | Declared | Notes |
|------------|----------|-------|
| Vue | ^3.5.45 | Composition API, `<script setup>` |
| TypeScript | ^5.9.3 | `npm run typecheck` is `vue-tsc --noEmit` |
| Vue Router | ^5.5.0 | Routes in `ui/src/router/routes.ts` (`main.ts` builds the router from it), every page lazy-loaded |
| Pinia | ^4.0.3 | State management |
| Vite | ^8.3.8 | Build tool |
| axios | ^1.21.1 | HTTP client in `ui/src/api/client.ts` |
| ECharts | ^6.1.0 | Metrics charts |
| Vitest | ^4.1.4 | Unit tests |
| Playwright | ^1.65.0 | End-to-end tests |
| Quasar | ^2.35.4 | **Declared but never imported in `ui/src`**; only `vite.config.ts` names it, in a chunk rule |

Counts are not committed here: they change with almost every pull request. Run the command for the one
you need (from the repository root):

| What | Command |
|------|---------|
| Routed page components | `fd -e vue . ui/src/pages \| wc -l` |
| Reusable components (excluding tests) | `fd -e vue . ui/src/components \| rg -v __tests__ \| wc -l` |
| Pinia stores (excluding tests) | `fd -e ts . ui/src/stores \| rg -v '\.test\.ts\|__tests__' \| wc -l` |
| Composables | `fd -e ts . ui/src/composables \| rg -v __tests__ \| wc -l` |
| Unit test files / `it`+`test` calls | `fd '\.test\.ts$' ui/src \| wc -l`; `rg --no-filename -c '^\s*(it\|test)\(' ui/src --glob '*.test.ts' \| awk '{s+=$1} END{print s}'` |
| End-to-end spec files / `test` calls | `fd '\.spec\.ts$' ui/tests/e2e \| wc -l`; `rg --no-filename -c '^\s*test\(' ui/tests/e2e --glob '*.spec.ts' \| awk '{s+=$1} END{print s}'` |

The e2e command counts `test(` calls once. Playwright runs each across the browsers its config lists,
so the number of executed scenarios is higher.

---

## 3. Pages and routes

"Linked from" is read from the output of the navigation-target
command below (re-run at commit 0648bab for this section); "none" would mean no nav item and no page
links to that route. The size of a page is `wc -l` of its file, and is not committed here. The top-bar menu entries are written in `ui/src/layouts/MainLayout.vue` as
`to: '/path'` and drawn by `ui/src/components/NavMenu.vue`, so the pattern includes that form.

**Command:**

```bash
rg -n --no-heading -o "(to=\"[^\"]+\"|:to=\"[^\"]+\"|to: '[^']+'|router\.(push|replace)\([^)]*\)|href=\"/[^\"]*\")" ui/src \
  --glob '*.vue' --glob '*.ts' --glob '!**/*.test.ts' --glob '!**/__tests__/**' | sort -u
```

| Route | Page | Linked from |
|-------|------|-------------|
| `/` | Devices | top bar, Device page |
| `/devices/differences` | Settings that differ (the drifted devices and those not sent, each with the settings that differ in its last reading; ticked devices get their saved settings sent, one after another) | top bar (Drift), Devices, Past checks, Drift trends, Drift schedules |
| `/devices/:id` | Device page, Overview tab (facts, name, live state, differences, login, control) | Devices, Past checks, Task details |
| `/devices/:id/settings` | Device page, Settings tab (templates in use, settings table, overrides, apply, last reading of the device and create template from it) | the tabs of the device page |
| `/devices/:id/history` | Device page, History tab (what was set here with rollback, what the device had) | the tabs of the device page |
| `/templates` | Configuration templates | top bar, Template detail |
| `/templates/common-settings` | Common settings (compare the imports of several devices, save what they share as a template) | Templates |
| `/templates/:id` | Template detail | Templates |
| `/drift/schedules` | Drift schedules (create, edit, enable or disable, delete, recent runs; see section 5) | Settings that differ |
| `/drift/reports` | Past checks (the recorded drift items, with Resolve) | Settings that differ |
| `/drift/trends` | Drift trends | Settings that differ |
| `/export/backup` | Backup management | top bar (Export & Import) |
| `/export/gitops` | GitOps export | top bar (Export & Import) |
| `/export/history` | Export history | top bar (Export & Import) |
| `/export/:id` | Export result | Export history |
| `/import/history` | Import history | top bar (Export & Import) |
| `/import/:id` | Import result | Import history |
| `/plugins` | Redirects to Backup management (the former Plugins page) | old links |
| `/dashboard` | Metrics dashboard | top bar |
| `/admin` | Admin settings (admin key rotation, router test, configuration) | top bar |
| `/notifications/channels` | Notification channels | top bar (Notifications), Channel detail |
| `/notifications/channels/:id` | Channel detail | Channels |
| `/notifications/rules` | Notification rules | top bar (Notifications) |
| `/notifications/history` | Notification history | top bar (Notifications) |
| `/provisioning` | Provisioning dashboard | top bar (Provisioning) |
| `/provisioning/tasks` | Provisioning tasks | top bar (Provisioning), Provisioning dashboard, Task details |
| `/provisioning/tasks/:id` | Task details | Tasks, dashboard |
| `/provisioning/agents` | Provisioning agents | top bar (Provisioning), Provisioning dashboard |

Any other path falls through to the Devices page.

### Pages a user cannot reach by clicking

None. A page is reachable when a chain of links leads to it from the top bar. The top bar links
Devices, Templates, Drift, Metrics and Admin, and has three menus: Notifications (channels, rules, history), Provisioning (dashboard, tasks, agents) and
Export & Import (backup, GitOps, export history, import history). The three drift pages are linked from
Settings that differ. Every other route (the `:id` detail pages) is linked from its list page, and the
tabs of the device page from that page. This was fixed by
ginsys/shelly-manager#645 (ginsys/shelly-manager#641); a mocked end-to-end spec
(`ui/tests/e2e/nav-reachability.spec.ts`) walks the links.

Linked is not the same as working: the export and import detail pages answer from the
engine's memory, or else from the stored history record, which lacks the warnings of an export and the changes and warnings of an import (ginsys/shelly-manager#647). Both pages show the main fields
of a result (status, created time, duration, errors, warnings, and for an import the changes by
type, never their values; ginsys/shelly-manager#139). They do not show the export `output_path`,
`webhook_sent` and `metadata`, nor the import `metadata`. The export page downloads the file
through the API client, because a plain link sends no admin key; an import has no download because the
API has no such route. The import history page shows the statistics, and both history pages show the
error of a failed statistics request instead of zeros. The routes live in `ui/src/router/routes.ts`, and the unit
test `ui/src/__tests__/route-reachability.test.ts` fails when a route with no `:` in its path has no top-bar entry and
no link from another page (ginsys/shelly-manager#646). It does not check the pages with a path parameter (the `:id`
pages). The Playwright spec opens those it has data for; it lists no device, so it opens no device page. The unit test
reads source text, not the rendered page: it ignores comments and `<style>` blocks, but a link in a file that no
page imports still counts. The Playwright spec is what proves the links are rendered.

---

## 4. Components, stores and utilities

- **Components** (`ui/src/components`): the directories `backup/`, `bulk/` (the bulk dialog), `charts/`, `config/`, `devices/`, `gitops/`, `provisioning/` and `shared/`, and the
  top-level files `DataTable`, `FilterBar`, `PaginationBar`, `ExportPreviewForm`, `ImportPreviewForm`
  and `GitOpsConfigForm`.
- **Stores** (`ui/src/stores`): devices, deviceConfigNew, drift, export, import, metrics,
  notifications, provisioning, templates, typedConfig.
- **Composables:** `useError` (normalises an error into a message, suggestions and a retry flag),
  `useNotice` (`usePageError`: the same, but a failure the page cannot show goes to the app notice
  that `MainLayout` mounts; `useLateFailure` and `useLateResult` for what a page shows itself while
  it is open) and `useWebSocket`.
- **Utilities** (`ui/src/utils`): SMA parser and generator, strict JSON, JCS and SHA-256 helpers for
  the SMA integrity check, plugin schema helpers, config form helpers, the texts of the export formats,
  a version banner.

---

## 5. Features whose state is not obvious

- **Search for devices is on the Devices page** (`components/devices/DeviceSearch.vue`, `api/discovery.ts`).
  `POST /api/v1/discover` starts it, and the page reads `GET /api/v1/discover` every 2 seconds only while one
  runs. The state is one database row, so every server answers alike. The password goes in the request and is not
  kept by the page. A search started by `shelly-manager discover` is not recorded and does not show.

- **Check all devices** (ginsys/shelly-manager#1112) uses the same component, row and poll:
  `POST /api/v1/devices/check` starts it, and `kind` in `GET /api/v1/discover` says which of the two ran last.
  **Check now** in the Bulk Operations dialog is the same call with `device_ids` (ginsys/shelly-manager#1169):
  the dialog emits the ids and closes, and `DeviceSearch.check` starts it. `some_devices` in the state makes the page
  show the ticked check above the last check of all devices. A device whose `check_failed` says `no_answer` reads
  "no answer" in the Status column until it is seen again (`utils/deviceStatus.ts`).

- **Drift schedules run only when the scheduler is on, and the page now says whether it is.** The
  scheduler is off by default (`drift.scheduler_enabled`). The create, update, toggle and run-list
  routes work (ginsys/shelly-manager#279). The page reads `GET /api/v1/config/drift-scheduler` and,
  with the scheduler off, shows a banner and the badge "Scheduler off" on an enabled schedule; a
  disabled schedule reads "Disabled", and a failed read of the state shows its own banner and never
  claims the scheduler is off. The state is that of the one server that answers, so replicas
  configured differently differ. The page also creates and edits a schedule (a form with a cron
  preset or a custom spec, and one of three device choices: all devices, chosen devices, or a type
  and status filter), enables or disables it, deletes it, and lists its recent runs when a card is
  opened (started, status, duration, error; newest first). The form sends at most one of the device
  list and the filter (neither for all devices), and waits with Save until a chosen list or a filter has something in it.
  Only a new schedule has an Enabled box: an edit sends no `enabled`, so a save never undoes the card's Enable or Disable. The
  server checks the cron spec, the devices and the filter, and its refusal is shown as written.
  Saving can skip a run that is already due, and a changed schedule restarts its timer. The list
  route answers every schedule at once with no paging, so the page has no pager. Not in the UI: a
  view of one run's results (the server has no route for it).

  ![Drift schedules with the scheduler off](images/drift-schedules-scheduler-off.png)
  ![Drift schedules with the scheduler on](images/drift-schedules-scheduler-on.png)
  ![Drift schedules when the scheduler state could not be read](images/drift-schedules-status-unreadable.png)
  ![New drift schedule, filtering by type and status](images/drift-schedule-form.png)
  ![New drift schedule with chosen devices and nothing chosen: Save waits](images/drift-schedule-form-chosen.png)
  ![A schedule card with its recent runs open](images/drift-schedules-recent-runs.png)

- **Rolling the desired configuration back** (ginsys/shelly-manager#775). The "What was set here"
  card on the History tab of the device page (`components/config/DesiredRollbackCard.vue`) lists the versions that
  `GET /devices/{id}/desired-config/history` returns and rolls one back with `POST
  /devices/{id}/config/new/rollback`. The confirm shows the difference with the current desired configuration
  (`utils/desiredDiff.ts`; secrets are not compared), the templates that are detached and the way back. A 409
  with paths keeps the dialog open with one input per path, and the typed secrets live in that dialog only.
  "Go back to this" is off while the Settings tab has changes not saved and until the page has read the current configuration, and
  the card reads its versions again each time the page finishes a read, and a failed read leaves the list it
  already shows. A rollback sends nothing to the device; while the
  page is open, it compares the new desired configuration with the last reading, and the operator applies. The "What the device had"
  card beside it lists the reads (`source` `import`) from the configuration history; other records are in a closed
  line below both.

  ![The History tab of the device page](images/device-page-history.png)

  ![The confirm dialog: the difference, the detached templates, the way back](images/desired-rollback-confirm.png)

  ![A version that needs a secret asks for it in the same dialog](images/desired-rollback-secret-prompt.png)

- **One section for what the device holds** (ginsys/shelly-manager#1061). "On the device" shows the date of the
  last reading, what changed since the reading before, and everything the device reported in its own names. The
  settings of the reading stand in the settings table. Opening the Settings tab reads the device once, and "Read
  again" reads it again and reloads the tab; both keep the reading.

- **One table says what is set and what the device has** (ginsys/shelly-manager#1067). The Settings tab starts with
  every setting: what is set here and its source, what the last reading holds, and the state the server gave it
  (`comparison` in `GET /devices/{id}/desired-config`). The page compares nothing itself. It replaces "Verify
  Device", the read-only list of wanted settings, "Show Sources" and "Raw JSON".

- **A setting is changed in its line, and nowhere else** (ginsys/shelly-manager#1067). The lines write one body, and
  one bar (`components/config/SettingsChangeBar.vue`) names each change and saves it. A line's box is
  `ConfigSchemaField` with `bare`; a list of plain values and the actions have their list box. Lists of channels,
  settings apply cannot write, keys the schema does not name and values that another setting puts there have none,
  and show **Reset** where the device has its own value. A channel's row (relay, input, light) is known by the
  channel id, never by its place in the list, so what is typed stays with its channel; in a list whose ids are all
  0 the place is the id, as for the server, and a list in which two entries share an id has no boxes.

- **One press saves and sends** (ginsys/shelly-manager#1067). The bar's main button saves and, only after a save that
  worked, sends to the device whose button was pressed; "Send to device" at the top sends what is already saved. What
  came of it is worded in `utils/sendOutcome.ts`: "sent" is said only where the server answered that it wrote, "not
  sent" only for a status it gives before it writes (not 409), and every other failure is "not known". The apply
  request waits `APPLY_TIMEOUT_MS`, longer than the client's default.

- **Settings a device does not have** (ginsys/shelly-manager#1107). The server names them in `not_sent`;
  `utils/notSent.ts` words the one sentence the table, the end of a send and a bulk row use.

- **Open changes survive a refresh** (ginsys/shelly-manager#855). The page reloads the saved overrides into its body
  only while nothing is changed. If the saved overrides change under open changes (a rollback does this), they are
  kept, a notice says so, and saving is off until Discard loads the saved overrides. A save reads them again first,
  so a change saved from another browser is seen too; one saved between that read and the save is overwritten.
- **Drift compares with the desired configuration**, the one apply writes and verify reads, and no
  longer with the stored import record (ginsys/shelly-manager#606). A device with no desired
  configuration cannot be checked: the drift route answers 404 and a bulk run marks it skipped.
- **No page shows plugins** (ginsys/shelly-manager#1115). The server's plugins are the export and import
  formats, and each export choice says what it makes (`utils/format-texts.ts`; a name it does not know
  shows the server's description). The pages say "Export format" or "Import format". There is no backend
  model for stored plugin configuration (ginsys/shelly-manager#290).

- **A list of channels (relays) shows and edits as fields, not as JSON** (ginsys/shelly-manager#765).
  The device configuration view shows a nested value by its shape: an object as fields, a list of
  objects as one group per item, a list of plain values as a comma list. The override editor shows one
  fieldset per relay, keyed by the relay `id` as the server merges lists by id, and an override holds
  only the relays and fields changed. It offers no add or remove: the schema fixes no length. A list
  whose items share an id stays one JSON box. A save the server refuses shows each field error under
  its field. The template detail page is unchanged.
- **A template form offers what Apply can write** (ginsys/shelly-manager#1105): `offeredSections` in
  `utils/config-form.ts` drops every other field the schema marks, unless the template holds a value there, which
  the field then offers to **Remove**. The override editor of a device is unchanged.
- **The devices of a template** (ginsys/shelly-manager#1056): the template page
  (`components/templates/TemplateDevices.vue`) lists the devices by name in four groups (uses it, can take
  it, cannot take it, could not be checked), from `GET /config/template-fit`. The operator ticks devices and
  assigns them, one request each with one result line each, or removes the template from a device. The page
  chooses no position: a template is added last.
- **Whether every device takes a template** (ginsys/shelly-manager#1120): the template list has a mark and the
  template page a card with one line per refused setting, from the `every_device` field of the template. The words
  are in `utils/everyDevice.ts`; the server decides.
- **The base template** (ginsys/shelly-manager#1120): the same card marks a template as the base template or takes
  the mark off (`PUT` and `DELETE /config/templates/new/{id}/base`), and the list shows it beside the name. The
  reasons a template cannot be it are sentences from the server (`base_refused`).
- **The templates of a device** (ginsys/shelly-manager#1056): one line on the Settings tab
  (`components/config/DeviceTemplatesLine.vue`) names them in their order and adds or removes one at once, without
  sending. Its choice comes from `GET /config/template-fit?device_id=`, and both pages word an answer with
  `utils/templateFit.ts`. It replaces the status card, the templates card and the dialog that took a template id.

  ![The template page with its devices in four groups](images/template-devices.png)

- **Export and import.** Export preview reads the live plugin registry and the backend schemas;
  browser import preview is SMA-only and registry-gated; SMA uses strict `2026.1`
  (ginsys/shelly-manager#268). A non-preview `POST /import` restores devices, templates and
  discovered devices in one transaction (ginsys/shelly-manager#284); the browser has no restore UI
  for it. A stored backup can be checked from Backup Management (`POST /import/restore-preview`,
  the file's presence and size only), then staged (`POST /import/restore`); the server applies a
  staged restore at its next start. The page shows the staged restore with Cancel (`DELETE`) and the
  last result (`GET /import/restore`). With PostgreSQL or MySQL the status says `applies: now`: the
  window checks the file as it opens, shows what it holds, and **Put back** replaces the data at once
  (ginsys/shelly-manager#1114). **Upload a backup file** above the list sends a file from the person's
  computer (`POST /import/backup-file`), which adds an entry and restores nothing; where a read of
  the status finds a put back running, the page says so and reads it again until it is done. Export
  to the device was retired in favour of apply (ginsys/shelly-manager#604).
- **The devices page reads the whole list** in one request (`listDevices({ all: true })`) and applies
  filter, search, sort and pages in the browser, in that order (`stores/devices.ts`). Its **Saved settings**
  column reads `config_applied`, `desired_config`, `settings_check` and `check_failed` of each row
  (`utils/settingsSent.ts`), and a line above the table counts and filters the devices whose settings
  were not sent, the drifted ones and those that could not be checked (ginsys/shelly-manager#1112).
- **No component has a `template` text**: the built app has no template compiler, so it renders nothing
  there (ginsys/shelly-manager#1110). `src/__tests__/noTemplateStrings.test.ts` fails on a `template:`
  that is written as a text in a source file.
- **The add form of the devices page** takes what the device routes take: any type (the names a
  search gives are suggestions), an address as the server judges it, and a MAC address of 12
  hexadecimal digits with or without separators. A refused save shows the server's reason. The list
  search finds a MAC address with or without separators (ginsys/shelly-manager#1025).
- **The name is changed in its place** on the page of one device (ginsys/shelly-manager#1066,
  `components/devices/DeviceNameField.vue`). The devices page keeps **"Rename"**, which took the place of the edit
  form: it has the name alone and says that the device's own name, hostname and MQTT ID stay as they are.
  A search keeps the name, and writes type and address again, so the pages ask for neither
  (ginsys/shelly-manager#1063).

  ![The Overview tab of a device page](images/device-page-overview.png)
- **Bulk operations** work from the devices page: a select column, a select-all for the visible rows
  and a Bulk Operations button that opens the dialog for exactly the picked ids
  (ginsys/shelly-manager#136). The selection is kept by device id across page changes. Opening the
  dialog checks the ticked devices that are not on the shown page with one unpaged list request
  (`page_size` 0) and drops those the server no longer lists, with one line under the selection
  count. A failed request keeps every device. Ticked devices on the shown page are not asked about,
  unless a load is running: the loaded rows are the truth for them (ginsys/shelly-manager#618). The card **Add to Past
  checks** records each difference on the Past checks page through
  `POST /api/v1/config/bulk-drift-detect-enhanced`. The card Download
  Configuration, saves the desired configuration of the picked devices as one JSON file through
  `POST /api/v1/config/bulk-download`. It reads the database and contacts no device, every secret in the
  file is masked, and the dialog says so and never shows a configuration itself. A device that
  cannot be read is listed with the reason. The route refuses more than 200 devices and the dialog shows
  its text (ginsys/shelly-manager#595). The dialog writes no device. The card **Send saved settings**
  opens Settings that differ with the ticked devices that are listed there already ticked
  (`components/devices/handOver.ts`, taken once, so a reload ticks nothing) and names the others;
  sending is that page's own, after its confirmation. The route `POST /api/v1/config/bulk-apply`
  stays for scripts; the UI does not call it (ginsys/shelly-manager#1169).
- **Page width:** a page takes the window. A route with `meta.narrow` (a page of one thing, or a form)
  keeps 1200 px, its breadcrumb too. A table wider than its place scrolls sideways in a frame around
  it (`overflow-x: auto`); where its rows hold nothing to focus, the frame has `tabindex="0"` and a name
  (ginsys/shelly-manager#1169).
- **Devices list refresh:** a Refresh button and an `R` shortcut reload the list; the rows stay on
  screen (dimmed, `aria-busy`) while it runs, and only the first load shows the loading text. The
  selection is kept, and a refresh copies the new name and address into ticked devices that are on
  the page. A list answer that a newer load has overtaken is dropped
  (ginsys/shelly-manager#80, ginsys/shelly-manager#618).
- **Firmware update:** the Firmware line of the Overview tab (`components/devices/FirmwareRow.vue`) checks for
  newer firmware on request and asks for an update once (`GET /devices/{id}/firmware`,
  `POST /devices/{id}/firmware/update`). The page follows it by reading the device; the state is kept outside the
  page in `components/devices/firmwareUpdate.ts` (ginsys/shelly-manager#1109). Where a first-generation device
  offers nothing, the check's answer can carry the version of Shelly's list (`from_list`, `model`, `list_unread`);
  the start then sends `from_list`, never an address.
- **Device login:** **change** beside **Login** on the Overview tab of the device page opens the Device Login card
  for the device's own credentials (`PUT /devices/{id}/config/auth`). **Read settings from device**, in the Settings
  card of that tab,
  reads that device's settings into the manager (`POST /devices/{id}/config/import`); the words for a failed read are in
  `components/devices/searchReasons.ts`, shared with the search result.
- **Metrics** use a WebSocket stream with a REST fallback; the message contract is typed in
  `ui/src/api/metricsContract.ts`. The REST client reuses those types for the dashboard,
  notification and resolution answers; `ui/src/api/metrics.ts` types the test-alert answer from its
  Go struct. The dashboard page loads its three REST panels with `Promise.allSettled`, so one
  failing endpoint empties only its own panel.
- **Admin key:** the dialog's key is kept in `localStorage` (`ui/src/api/adminKey.ts`) until "Forget
  key" or a refusal by the server, and every open tab follows. `VITE_ADMIN_KEY` (set at build time)
  and `window.__ADMIN_KEY__` are development sources; a production build has no supported way to get
  the key that way (ginsys/shelly-manager#619). `/version` says `admin_auth`: with `none` the client
  sends no key and the header has no key buttons. Where `/version` also does not say
  `provisioning_open`, the server's agent has no port of its own and the provisioning pages show
  only why the Wi-Fi agent is switched off (`ui/src/api/serverAuth.ts`,
  `ui/src/layouts/MainLayout.vue`).
- **Admin key rotation:** the `/admin` page (`ui/src/pages/AdminSettingsPage.vue`) takes the new key
  in two password fields and rotates only when both match. A key that starts or ends with a space is
  refused on the page, because the key travels in a header that drops such spaces and the server
  would store it as typed. After a rotation `rotateAdminKey` (`ui/src/api/admin.ts`) stores the new key as
  the entered key, so this browser sends it at once, ahead of `VITE_ADMIN_KEY` and `window.__ADMIN_KEY__`.
  The page says the change is in memory only: a server restart brings back the configured key, and
  other clients keep failing until they are given the new key. The server has no rule about what
  counts as a usable key, and making a rotation durable needs a storage decision that no ticket
  carries yet.
- **Configuration card:** `ui/src/components/ConfigurationCard.vue` shows, read only, what
  `GET /api/v1/admin/configuration` answers. The server decides which values may be sent; the card
  shows them as they come. The page raises the card's `reload` after a rotation.

- **Provisioning agents and enrolment** (ginsys/shelly-manager#638): the `/provisioning/agents` page
  (`ui/src/pages/ProvisioningAgentsPage.vue`) shows each agent's enrolment state (`legacy`, `pending`,
  `preapproved`, `approved`, `rejected`) and, for an agent enrolled by key, its fingerprint. A "Waiting for
  approval" section lists the `pending` agents with their fingerprints, to compare with the one in the
  agent's own log; the name there is what the agent sent. Approve (`pending`, `rejected`) and
  Reject (`pending`, `preapproved`, `approved`) call `POST /api/v1/provisioner/agents/{id}/approve` and
  `/reject`, and a form pre-approves a fingerprint with `POST /api/v1/provisioner/enrolments`; the list is
  loaded again after each act. Reject asks first and says it fails the agent's assigned and in-progress
  tasks; approving a rejected row asks too. A refusal (`404`, `409`, `400`) shows the server's message above
  the table. The Activity column shows only `online`, `busy` or `offline`, and the summary counts only keyless
  and approved agents, because the manager stores the state name in `status` until an enrolled agent
  registers (a pending row has `pending`, a just approved one `approved`). The list never carries the key, the
  challenge or the token hash. Not in the UI: the manager's `security.agent_enrolment` mode (no route
  returns it), deleting an agent, and cancelling the pending tasks of a rejected agent.

  ![Provisioning agents with a pending, an approved and a keyless agent](images/provisioning-agents-enrolment.png)

- **One new device from the web page** (ginsys/shelly-manager#961): the dashboard's **Set up a new device** form
  (`ui/src/components/provisioning/NewDeviceSetup.vue`) asks for the device's own network name, the Wi-Fi name
  and the Wi-Fi password, creates a `provision_named_device` task and links to it. The task page shows the
  device's model, hardware address and generation as the agent read them, why a task waits when the agent needs
  an update, and what the agent reports. A setup whose end nobody saw reads "Not known"
  (`ui/src/components/provisioning/TaskStatusBadge.vue`). It replaces the "Bulk Provisioning" card. Not in the UI: a list of devices in range, several
  devices at once, and a check that the device joined. Before and after:

  ![Provisioning dashboard with the Bulk Provisioning card](images/provisioning-dashboard-before.png)

  ![Provisioning dashboard with the form for one new device](images/provisioning-dashboard-after.png)

- **The session page** (ginsys/shelly-manager#1121): the dashboard's **Set up new devices** card
  (`ui/src/components/provisioning/ProvisioningSession.vue`, `ui/src/api/session.ts`) starts and stops a session
  and lists its devices with their state. It reads the session every 10 seconds while one runs or a device waits
  to be configured and every 60 otherwise, not while the page is hidden or left, and waits as long as a refused
  read says. It replaces the form for one new device. With **Ask before each device** (ginsys/shelly-manager#1124)
  each new row has **Set up** and **Skip**, and **Change for this device** for another name, template, Wi-Fi or
  login. A device that was not seen has **Look again**, and **Try again** where its setup was not known to have
  worked; a device that is in the list has **Open device**. Not in the UI: a task for one chosen device or an open
  Wi-Fi.

  ![Provisioning dashboard with a running session](images/provisioning-session-running.png)

---

## 6. Phase 7 API integration issues (ginsys/shelly-manager#128 to ginsys/shelly-manager#139)

State read from GitHub on 2026-11-19 with `gh api graphql` (`closedByPullRequestsReferences`).

| Issue | Subject | State | Closed by |
|-------|---------|-------|-----------|
| ginsys/shelly-manager#128 | Provisioning API | closed, completed 2026-04-14 | ginsys/shelly-manager#191 |
| ginsys/shelly-manager#129 | Drift detection API | closed, completed 2026-04-14 | ginsys/shelly-manager#187 |
| ginsys/shelly-manager#130 | Device config API | closed, completed 2026-04-13 | ginsys/shelly-manager#189 |
| ginsys/shelly-manager#131 | Export system API | closed, not planned 2026-07-21 | no pull request |
| ginsys/shelly-manager#132 | Device management CRUD | closed, completed 2026-04-13 | ginsys/shelly-manager#182 |
| ginsys/shelly-manager#133 | Notification API | closed, not planned 2026-07-21 | no pull request |
| ginsys/shelly-manager#134 | Metrics REST response-shape alignment | closed, completed 2026-11-19 | ginsys/shelly-manager#691 |
| ginsys/shelly-manager#135 | Typed config | closed, not planned 2026-07-21 | no pull request |
| ginsys/shelly-manager#136 | Bulk operations (selection and dialog) | closed, completed 2026-11-18 | ginsys/shelly-manager#613 |
| ginsys/shelly-manager#137 | Capability-specific config UI | closed, completed 2026-11-12 | ginsys/shelly-manager#499 |
| ginsys/shelly-manager#138 | Admin key rotation | closed, completed 2026-07-21 | no pull request recorded |
| ginsys/shelly-manager#139 | Polish export/import detail pages | closed, completed 2026-11-19 | the pull request that carries this line |

---

## 7. Open work

Open frontend issues (label `area: frontend`) at 2026-11-19:

| Issue | Subject |
|-------|---------|
| ginsys/shelly-manager#619 | A production build has no supported way to get the admin key (pull requests in flight) |
| ginsys/shelly-manager#290 | Design the plugin configuration model (no page shows plugins) |

ginsys/shelly-manager#250 (the notification pages and the notification API disagreed) was fixed after
that date. It left one frontend issue, found on 2026-11-20: ginsys/shelly-manager#744, a notification
channel could not be created from the page because the create form had no config fields. That is fixed: the
form has the fields of each type, and a refused config shows the server's reason. Editing a channel's config
from the channel page (ginsys/shelly-manager#783) is fixed too: the page has an Edit mode with the same
fields, and a stored credential (the URL, the headers, the secret) is kept or replaced as the user chooses.
What is left is the channel's name, description and type, which the page cannot change, and the config keys
the form does not show (a template, a timeout, retries, a Slack icon), which a save keeps as they are.

Also parked, not frontend-labelled: ginsys/shelly-manager#249 (export/import routes the frontend
calls that the backend does not have). Parked issues are not next work.

---

## 8. Technical debt

Found by reading the code at this commit; not a plan.

1. **The end-to-end reachability spec keeps its own path list** (section 3). The unit test reads the
   route table (`ui/src/router/routes.ts`); the Playwright spec does not, so a new `:id` page is
   checked only if someone adds it to the spec.
2. **Quasar is a dependency nothing imports** (section 2).
3. **Large pages:** `BackupManagementPage.vue`, `MetricsDashboardPage.vue` and
   `DeviceSettingsTab.vue`. Read the size with `wc -l ui/src/pages/*.vue | sort -n`.
4. **One shared form, three forms:** only `ExportPreviewForm` uses `shared/SchemaForm.vue`;
   `ImportPreviewForm` and `GitOpsConfigForm` do not.
5. **No generated API client.** The API functions measured in section 1 are written by hand. The coverage
   is measured by `ui/src/__tests__/api-coverage.test.ts` (ginsys/shelly-manager#643), which also fails when a
   function gains or loses its last UI caller without `NO_UI_CALLER` changing; it does not check that a
   referenced function is called on a live path, and no figure of it is committed.
6. **No page calls `alert(` any more** (ginsys/shelly-manager#614), and
   `ui/src/pages/__tests__/noAlertPages.test.ts` fails if one does. A store action (add, modify,
   remove, cancel, resolve, refresh, bulk, create, update) only rethrows its failure and sets no
   error field, so the store's error field (`channelsError`, `tasksError`, `error` and the like)
   stays the failure of the last list load, and a failed delete or create no longer blanks the table
   (ginsys/shelly-manager#701). The page that acted shows the failure of its own action: in an error
   panel above the list (`usePageError`), or inside the dialog that stays open (a string the dialog
   holds). A dialog closed with Cancel while its request runs hands the failure to the page panel
   (or to the app notice when another dialog covers the panel), so a failure is never left in a
   dialog nobody sees. A page that calls the API itself (the metrics dashboard, the template detail) shows a
   failure in an error panel, and a success in one status line. A failure that arrives after the
   user left the page, or while a dialog covers the page panel, shows in one app notice
   (ginsys/shelly-manager#648): such a page takes its error from `usePageError` instead of
   `useError`, and a dialog calls `useLateFailure`, which shows the failure there only when the page
   is already gone or the dialog is covered. The end of a send, which the Settings tab of the device page
   shows at its foot, goes to the same notice once the page is gone, another tab is shown or the page moved to another
   device (`useLateResult`), as a notice for a success and as a warning otherwise
   (ginsys/shelly-manager#660). While an action runs, its store raises the same `loading` flag as a
   list load, so the table shows "Loading…" until the action ends. The metrics store's
   `fetchStatus()` returns whether the status was read, so the page can say a control worked and the
   status could not be refreshed. The guard reads pages only: a component or a composable could still
   call `alert(`. Command:
   `rg -n '\balert\(' ui/src --glob '*.vue' --glob '*.ts' --glob '!**/*.test.ts' --glob '!**/__tests__/**'`.

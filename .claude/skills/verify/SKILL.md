---
name: verify
description: Build GoLC, drive a real scan through the web UI the way a customer does, and drive the ResultsAll dashboard to observe changes at their surface. Use when verifying changes to golc.go, golc-launcher.go, ResultsAll.go, or pkg/utils report generation.
---

# Verifying GoLC

Two surfaces: the **launcher** (`golc-launcher`, config UI + scanner, writes `Results/`) and
the **ResultsAll dashboard** (HTTP + HTML, reads `Results/`). Most report changes need both
— scan once through the UI, then drive the dashboard against the output.

## Build

Three binaries from one module, selected by build tag — same commands as
`create_release_sample.sh`:

```bash
go build -tags=launcher   -o "$WS/golc-launcher" golc-launcher.go golc.go   # config UI + scanner
go build -tags=resultsall -o "$WS/ResultsAll"    ResultsAll.go              # dashboard
```

`golc.go` carries `//go:build launcher || engine`; the `engine` tag exists so the root
package's scanner tests can compile without the UI — `go test -tags=engine,launcher .` for
`golc*_test.go` (with `launcher` too, so `golc-launcher_test.go` is included), `go test
-tags=resultsall .` for `ResultsAll_test.go` and
`deselection_test.go`.

Both binaries `chdir` to their own directory, so `Results/`, `Logs/` and `config.json` sit
next to the binary. Copy the binaries into an isolated workspace and work there — never
scan into the repo checkout. `./golc-launcher --version` reports the stamped release.

## Run a real scan — through the web UI, not a hand-written config.json

**This is the only route worth verifying**, because it is the only one customers use, and
because a hand-written `config.json` silently measures a *different product*.
The page (`templates/launcher.html`) leaves out four groups **by default** (tests and docs,
third-party code, build output, generated files). A config copied from `config_sample.json`
leaves `FolderKeywords` and `FileNamePatterns` empty, so it measures GoLC with its defaults
switched off.

That cost a real false finding once: a SonarQube comparison concluded "GoLC over-counts
minified files and test code" and recommended exclusions that already existed and were on.
The bug was in the harness.

Start the launcher and read back the URL it prints — `GOLC_PORT` (legacy
`GOLC_WEBUI_PORT`, default 8091) is a *preference*, not a promise: `findFreePort` falls back
to any free port when it is taken. It also opens a browser tab at startup, which is
harmless but surprising in a scripted run.

```bash
cd "$WS" && GOLC_PORT=8199 ./golc-launcher > launcher.log 2>&1 &
until grep -q 'started on' launcher.log; do sleep 0.3; done
PORT=$(sed -n 's#.*localhost:\([0-9]*\).*#\1#p' launcher.log)
```

Then `POST /api/run` with `{"Platform":…,"Config":…}` — exactly what the page's
`readForm()` sends. Send the two exclusion lists as the browser would, or you are back
to measuring defaults-off:

```jsonc
{"Platform":"Github","Config":{
  "Users":"…","AccessToken":"…","Organization":"…",
  "Repos":"repo-a, repo-b","Project":"","Branch":"","DefaultBranch":true,"SkipMissingBranch":false,
  "Multithreading":true,"Workers":10,"NumberWorkerRepos":10,"WorkDir":"","CloneTimeout":15,
  "FileExclusion":"","ExtExclusion":[],"ExcludePaths":[],"Org":true,
  "ExcludeTests":true,"ExcludeVendor":true,"ExcludeBuild":true,
  "ExcludeGenerated":true,
  "FolderKeywords":["test","tests","spec","specs","e2e","testdata","fixtures","mock",
    "mocks","integration","doc","docs","vendor","node_modules","bower_components",
    "third_party","external","dist","build","out","target","bin","coverage"],
  "FileNamePatterns":["*_test.*","test_*.*","*.test.*","*.spec.*","*_spec.*","*Test.*",
    "*Tests.*","*.min.*","*.Designer.*","*.g.cs","*.generated.*","*.pb.go","*_pb2.py",
    "*.pb.cc","*.pb.h"],
  "ResultByFile":true,"ResultAll":true}}
```

Copy both lists from `groups` in `templates/launcher.html`
rather than from here, and say in any write-up which configuration produced a figure.
The `Exclude*` flags only record each group's Leave out / Count choice — the
engine reads `FolderKeywords`, `FileNamePatterns`, `ExtExclusion` and `ExcludePaths`.

Then poll until it finishes:

```bash
until curl -s localhost:$PORT/api/status | grep -q '"running":false'; do sleep 3; done
```

`/api/status` is what the page polls: `running`, `stopped`, `phase`, `current`, `total`,
`skipped`, `error`, `elapsedMs`, and `active`, the repositories in progress with their step.
`phase` walks `idle → identifying → analyzing → reporting → complete` (or `error`). The steps
come from the log lines `logRepoStep` writes in `golc.go`. `/api/summary` gives the outcome. `/api/events` is the
SSE stream behind the page's log and replays its buffer to a late subscriber, so it is the
better surface when the *progress reporting itself* is what changed.

What the route does that a script would forget: `/api/run` merges your `Config` over
`platformDefaults` and **writes `config.json`** (so inspect that file when a run
misbehaves — and `chmod 600` it, it holds a live token), then deletes `Results/` before
spawning the scanner. Other answers: 400 unknown platform, 409 already running. `POST
/api/stop` kills the child.

`--internal-run <PlatformKey>` is how the launcher spawns its own analysis subprocess. Reach
for it directly only to reproduce an engine bug without HTTP in the way; it reads the
`config.json` the UI last wrote (or `$GOLC_CONFIG_FILE`).

### Platforms

| Key | Notes |
|---|---|
| `Github`, `GithubEnterprise` | GHE also needs `Url`; `Baseapi` is derived from it |
| `Gitlab` | `Organization` is a comma-separated list of group slugs, blank to auto-discover |
| `BitBucket`, `BitBucketSRV` | Cloud takes `Workspace`; DC takes `Url` |
| `Azure`, `AzureServer` | both accept `Project` and `Repos` |
| `File` | scans `Directory` locally — no credentials, the fastest way to check report plumbing |

Dispatch inside `golc.go` is on the config's `DevOps` field, not the platform key, so
`AzureServer` (`DevOps: "azure"`) runs the same connector as the hosted service. Its
defaults are derived from `Azure`'s at init minus `Url`, so **`Url` must be supplied** and
the two cannot drift apart.

Two things are specific to Azure DevOps Server: `Organization` is the *collection* (the path
segment before the project, usually `DefaultCollection`), and a non-empty `Users` switches
the connector to `user:token` basic auth and turns on the NTLM negotiator for
Windows-authenticated servers. Leave `Users` empty when authenticating with a PAT. NTLM
authenticates a connection rather than a request, so each request gets its own connection
pool — if you touch `pkg/devops/getazure/ntlm.go`, verify under concurrent workers, since
the failure it fixes only appears there (a shared pool lost 2 of 30 repos).

Credentials for existing test orgs live outside the repo — ask the user; e.g.
`~/golc-env/*.env`, which must be **sourced**, not parsed: some tokens contain characters
the shell expands, so a regex yields a different string from the one git sees.

**Keep scans small and fast.** `Repos` is a comma-separated include-list — pick the smallest
repos so cloning takes seconds:

```bash
curl -s -H "Authorization: Bearer $TOKEN" \
  "https://api.github.com/orgs/$ORG/repos?per_page=100&type=all&sort=size&direction=asc" \
  | python3 -c "import json,sys; d=json.load(sys.stdin); \
      print(', '.join(r['name'] for r in sorted([x for x in d if not x['archived'] and x['size']>0], \
      key=lambda r:r['size'])[:35]))"
```

35 small repos ≈ 35 seconds and exercises the >30 truncation in the global report's
top-repositories table. Delete the workspace afterwards — it holds a token in
`config.json`.

## Comparing a count against SonarQube's `ncloc`

**Match the scope by reading SonarQube's own file list. Never reconstruct it, and never
build a corpus.** Given the same files the two tools agree to within a couple of percent, so
any large gap is a scope difference until proven otherwise — and every reported "GoLC
over-counts by 500%" has turned out to be one.

Ask the server which files it actually analysed, hard-link exactly those into a tree, and
scan that tree with GoLC's **own exclusions off** — the scope is already SonarQube's, so
applying the presets on top subtracts twice:

```bash
curl -s -u "$TOKEN:" --get "$SQ/api/measures/component_tree" \
  --data-urlencode "component=$PROJECT_KEY" --data-urlencode "metricKeys=ncloc" \
  --data-urlencode "qualifiers=FIL" --data-urlencode "ps=500" --data-urlencode "p=$PAGE"
```

Measured this way on five real projects — 14,821 files, 1,998,879 lines of `ncloc` — GoLC
lands at **+1.5%**, with 13 of 26 language comparisons exact. Reconstructing the scope from
`sonar.sources` and `sonar.inclusions` by hand instead gave +8.4%, so the extra effort buys
worse error bars.

Compare against GoLC's **headline** total, which holds JSON out to match SonarQube.
`TotalCodeLines` in `Result_<repo>.json` is the raw figure and includes it.

### Traps that manufacture fake findings

- **`ncloc` is not one number per repository.** Three SonarQube projects analyse the
  `sonarcloud-webapp` repo and report 185,765 / 286,070 / 340,468 — an 83% spread from
  scanner configuration alone. Pin the **project key**, never the repository name. Getting
  this wrong made GoLC look 45% low when it was 0.9% high.
- **Never benchmark against `llvm-project`.** Its `sonar.sources` is pinned to 27
  hand-picked directories of a 30M-line monorepo, as a C++ analyzer regression corpus.
- **Build-model scanners see a different world.** Gradle, Maven and MSBuild tell the
  scanner what is test code and what a generator produced, so neither reaches `ncloc`.
  GoLC has no build model and cannot infer it — this is the largest structural difference,
  not a defect.
- **Infrastructure-as-code buckets.** Languages are named and grouped as in SonarQube,
  except IaC: SonarQube reports Kubernetes, GitHub Actions, CloudFormation and the like as
  `yaml` or `json`, GoLC under their own names. Fold them before comparing per language.
- **`sonar.yaml.activate` and `sonar.json.activate` default to false**, and
  `sonar.cobol.file.suffixes` defaults to empty, so those analyzers count nothing until
  switched on. C# and VB.NET need SonarScanner for .NET, which builds the project.
- **`sonar-scanner` writes a 40 MB+ `.scannerwork/` into the directory it scans.** Force
  `sonar.working.directory` elsewhere and check `find <dir> -name .scannerwork` is empty.

### Exercising the DevOps connectors

**Which platforms to scan, always through the web UI:**

- **The change touches specific platforms:** scan each of them.
- **The change touches code shared by all platforms** (cloning, counting, reports, the
  launcher): scan two platforms picked at random, and say which ones. `File` does not count
  as one of the two, because it clones nothing.

The connectors can only be tested against a real platform — local directories cannot reach
the Azure NTLM path, GitLab group discovery or Bitbucket DC pagination. Long-lived test
repositories already exist in `golc-`prefixed containers on each platform; ask the user for
the org, group or project name and point GoLC at it. Nothing local is required.

**Bitbucket Data Center runs locally**, in `~/golc-env/bitbucket-lab` (credentials in
`~/golc-env/golc-bb-onprem.env`). Its built-in license expires 3 hours after startup and a
restart renews it, so restart it first if it is stopped or has been up for more than about 2
hours:

```bash
docker ps --filter name=bitbucket-dc --format '{{.Status}}'      # empty = stopped
(cd ~/golc-env/bitbucket-lab && docker compose restart)          # keeps the repositories
until curl -s localhost:7990/status | grep -q '"RUNNING"'; do sleep 3; done   # 1-2 minutes
```

A full scan shows 31 repositories: the 30 in project `GOLC` and Bitbucket's own sample, which
adds 0 lines. `GOLC` may also hold `golc-no-default`, whose default branch does not exist.
If a restart is not enough, `redeploy.sh` in that folder wipes and rebuilds it:
ask the user before running it.

## Drive the dashboard

Ask the launcher for it, the way the "open results" button does:

```bash
curl -s -X POST localhost:$PORT/api/open-results   # → {"url":"http://localhost:8090"}
```

This route is worth preferring: it **kills any previous ResultsAll** before starting a new
one (the dashboard caches `Results/` at startup, so a survivor would serve the old scan),
picks a free port starting from `GOLC_RESULTS_PORT` (default 8090), and returns the URL it
actually bound. It needs the `ResultsAll` binary beside `golc-launcher` or in the cwd —
otherwise it answers with `"note":"ResultsAll binary not found"` and a URL that serves
nothing.

By hand, always set an explicit free port:

```bash
GOLC_RESULTS_PORT=8087 ./ResultsAll > results.log 2>&1 &   # never the default 8090
```

8090 is frequently taken (Docker binds it here), and `handleServerStartup` then prompts
interactively — which exits 1 in a non-TTY. An explicit port also makes
`TestServerFunctions/handleServerStartup_function` pass locally.

| Surface | Call |
|---|---|
| Page | `curl -s http://localhost:PORT/` |
| Totals and tables | `/api/global-info`, `/api/repositories`, `/api/languages`, `/api/scan-summary` |
| What did not get counted | `/api/skipped-repositories`, `/api/deselected` |
| One repository's detail page | `/repository/<key>` |
| Reports (built per request and not saved; the scan itself writes the `_full-scan` pair to `Results/`) | `/reports/global-report.pdf`, `/reports/repository-summary.csv` |
| Leave a folder out | `POST /api/repo-folders` with `{"Key":"<key>","Folder":"src/gen","Counted":false}` |
| Change selection | `POST /api/deselected` with `{"Keys":["<org>__<repo>__<branch>"]}`; `{"Keys":[]}` resets |

Keys are the result-file stem: `<org, project or direct GitLab group>__<repo>__<branch>`, with `/`
in any component replaced by `~` — except the `File` platform, whose results carry no org or
branch, so the key is the bare repo name. `POST` answers with
`{DeselectedCount, CountedRepositories, TotalLinesOfCode, RawTotalLinesOfCode, Ignored}`,
and refuses to deselect everything with 422. Both reports follow the selection: check the
file name in `Content-Disposition` (`_full-scan` or `_selection`) and the figures inside.

## Screenshots

No Playwright installed; headless Chrome works. The page is long, so render tall and
crop with `sips`:

```bash
"/Applications/Google Chrome.app/Contents/MacOS/Google Chrome" \
  --headless=new --disable-gpu --hide-scrollbars --no-sandbox \
  --window-size=1500,5200 --screenshot=shot.png --virtual-time-budget=7000 \
  http://localhost:8087/
sips --cropOffset 1290 0 -c 300 1500 shot.png --out bar.png   # selection bar + banner
```

## Driving the page's JavaScript (sorting, checkboxes)

`--screenshot` can't click, but Chrome's debugging protocol can, and Node's built-in
`WebSocket` is all it takes: start Chrome with `--headless=new --remote-debugging-port=9391
--user-data-dir=<temp>`, read the page's `webSocketDebuggerUrl` from
`http://127.0.0.1:9391/json`, then send `Runtime.evaluate` to find an element and
`Input.dispatchMouseEvent` (`mousePressed`, `mouseReleased`) at its position. The same
connection takes screenshots (`Page.captureScreenshot`) and saves downloads
(`Browser.setDownloadBehavior`).

Things to know:

- Every change reloads the page. Wait for `document.readyState` and for `#status` to stop
  saying "Recounting…" before reading a figure.
- Leaving out the last thing counted in a repository opens a `confirm()`: answer it with
  `Page.handleJavaScriptDialog`, or the page hangs. The 409 logged with it is expected.
- The dashboard reads `Results/` at startup. Restart it after editing those files by hand.

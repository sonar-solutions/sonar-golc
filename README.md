![Static Badge](https://img.shields.io/badge/Go-v1.25-blue:)
[![Quality Gate Status](https://sonarcloud.io/api/project_badges/measure?project=sonar-solutions_sonar-golc&metric=alert_status)](https://sonarcloud.io/summary/new_code?id=sonar-solutions_sonar-golc)
[![Lines of Code](https://sonarcloud.io/api/project_badges/measure?project=sonar-solutions_sonar-golc&metric=ncloc)](https://sonarcloud.io/summary/new_code?id=sonar-solutions_sonar-golc)

# GoLC: Go Line Counter

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="imgs/Logob-reversed.png">
  <img src="imgs/Logob.png" alt="GoLC logo" width="300">
</picture>

**GoLC** counts physical lines of source code across all programming languages supported by [SonarQube](https://www.sonarsource.com/knowledge/languages/), without running a full Sonar analysis.

It connects to your DevOps platform, counts one branch per repository, and presents the results in an interactive web dashboard with PDF, JSON, and CSV exports.

**Supported platforms:** GitHub.com · GitHub Enterprise Server · GitHub Enterprise Cloud (including data residency) · GitLab Cloud · GitLab Self-Managed · Bitbucket Cloud · Bitbucket Data Center · Azure DevOps Services · Azure DevOps Server · Local files/directories

---

## Table of Contents

- [Quick Start](#quick-start)
  - [Run the downloaded app](#run-the-downloaded-app)
  - [Run with Docker](#run-with-docker)
- [Configuration](#configuration)
  - [Required token permissions](#required-token-permissions)
    - [Azure DevOps Server](#azure-devops-server)
  - [Advanced options](#advanced-options)
  - [Which branch is counted](#which-branch-is-counted)
- [Reports](#reports)
  - [Refining the results](#refining-the-results)
- [Supported Languages](#supported-languages)
- [Execution Log](#execution-log)
- [Troubleshooting](#troubleshooting)
- [License](#license)

---

## Quick Start

Run GoLC from a downloaded release or from the container image. Both open the same
browser UI.

### Run the downloaded app

Download the latest release from the [Releases page](https://github.com/sonar-solutions/sonar-golc/releases).

Each archive contains two binaries:

| Binary | Purpose |
|--------|---------|
| `golc-launcher` / `golc-launcher.exe` | Browser-based launcher (start here) |
| `ResultsAll` / `ResultsAll.exe` | Results dashboard (launched automatically by `golc-launcher`) |

Run `golc-launcher` / `golc-launcher.exe`. The browser opens automatically to the GoLC UI (default: `http://localhost:8091`).

If it doesn't open, copy the URL printed in the terminal. Then:

1. **Choose your platform**: click the platform card.
2. **Enter credentials**: token, organization, and any other required fields. Previous settings are pre-filled automatically.
3. **Run Analysis**: click "Run Analysis" and watch the live progress bar.
4. **View Results**: click "View Results" when complete. The results dashboard opens automatically.

> **Ports are managed automatically.** If the default port is in use, GoLC picks the next free one. The actual URL is always printed on startup.

### Run with Docker

Each release is also published as a container image for `linux/amd64` and `linux/arm64`:

```
docker run --rm -p 8091:8091 -p 8090:8090 ghcr.io/sonar-solutions/sonar-golc:latest
```

Open `http://localhost:8091` and continue from step 1 above. Replace `latest` with a release tag (for example `V2.3`) to pin a version.

If a port is already in use on your machine, change the number before the colon. The container can't see which host port you picked for the results dashboard, so tell it with `GOLC_RESULTS_PUBLIC_PORT`, or "View Results" will open the wrong port:

```
docker run --rm -p 9091:8091 -p 9090:8090 -e GOLC_RESULTS_PUBLIC_PORT=9090 ghcr.io/sonar-solutions/sonar-golc:latest
```

> **Download your reports before stopping the container.** Nothing is kept after it stops, including your settings and tokens. Get the PDF, JSON and CSV reports from the results dashboard first.

To count **local files/directories**, mount the folder into the container and enter its container path (here `/src`) in the UI:

```
docker run --rm -p 8091:8091 -p 8090:8090 -v /path/to/code:/src:ro ghcr.io/sonar-solutions/sonar-golc:latest
```

Each directory is reported as one repository, named after its folder. When two folders
share a name, as `team-a/app` and `team-b/app` do, the report adds the parent folders it
needs to tell them apart (`team-a_app`, `team-b_app`). A directory listed twice is counted once.

---

## Configuration

Credentials are entered in the browser and saved automatically. No config file is needed for normal use.

### Required token permissions

| Platform | Required scopes |
|----------|----------------|
| GitHub / GitHub Enterprise | Classic PAT with `repo`, or fine-grained PAT with Contents: Read · Metadata: Read |
| GitLab | `read_api`, `read_repository` |
| Bitbucket Cloud | API token with scopes: `read:repository:bitbucket`, `read:project:bitbucket` |
| Bitbucket Data Center | Project: Read · Repository: Read |
| Azure DevOps | Code: Read · Project and Team: Read |
| Azure DevOps Server | Code: Read · Project and Team: Read |

#### GitHub

If your organization enforces SAML single sign-on, a classic PAT must be authorized for
that organization (**Configure SSO** next to the token). A fine-grained PAT must have the
organization as its resource owner, and may need an organization admin to approve it.
Until then, the organization's repositories do not appear in the scan.

#### GitHub Enterprise

The **GitHub Enterprise** card covers both self-hosted GitHub Enterprise Server and
GitHub Enterprise Cloud with data residency (a dedicated `*.ghe.com` address). Enter
your server's URL in the **Server URL** field. GoLC detects which variant it is
from the address and shows the result right under the field.

#### GitLab

`read_api` lists groups, projects and branches; `read_repository` is what allows the clone.
A token with only `read_api` cannot clone over HTTPS.

#### Bitbucket Cloud

Create an
[API token with scopes](https://support.atlassian.com/bitbucket-cloud/docs/using-api-tokens/),
choose **Bitbucket** as the app, and select the two scopes above. Enter your Atlassian
account email in the **Email address** field.

A workspace access token with **Projects: Read** and **Repositories: Read** also works:
leave **Email address** empty. A project access token with the same permissions only
reaches its own project, so also set **Specific project key**. Repository access tokens
are not supported, because they cannot read the project, which every scan looks up first.

#### Bitbucket Data Center

**Requires Bitbucket Server / Data Center 5.5 or later.** Tested on 8.19, 9.4 and 10.2.

Use an HTTP access token with **Project: Read** and **Repository: Read** permissions. A
personal token works on any supported version; project and repository tokens need Data
Center 7.18 or later. A project or repository token only reaches its own project or
repository. Passwords are not supported. GoLC sends the token as a Bearer header for both
the REST API and the clone, so it also works on servers where Basic authentication is
disabled, which is the default for new 10.x installs.

#### Azure DevOps

Create the personal access token for your organization only, not for
**All accessible organizations**.

#### Azure DevOps Server

**Requires Azure DevOps Server 2019 Update 1 or later.** TFS 2018 and older are not
supported.

Two fields differ from Azure DevOps Services:

| Field | What to enter |
|-------|---------------|
| **Collection** | The path segment before the project in your URL, usually `DefaultCollection`. In `https://azuredevops.company.com/DefaultCollection/my-project`, that is `DefaultCollection`. |
| **Server URL** | Your server address, e.g. `https://azuredevops.company.com/`. Repositories are cloned from this host. |

#### Windows / NTLM authentication

Azure DevOps Server is often deployed behind Windows authentication, where personal access
tokens are disabled. To use it, fill in the **Username** field as `DOMAIN\username`; the
token field is then treated as that account's password.

Leave **Username** empty if your server accepts a personal access token. That is the
default behaviour and is unaffected.

---

### Advanced options

Click **Show advanced options** on the configuration screen. Everything below is optional;
the defaults are appropriate for most scans.

Fields that do not apply to the platform you picked are hidden automatically.

#### Branch

**Analyze default branch only** (on by default) and **Specific branch name** choose which
branch is counted. See [Which branch is counted](#which-branch-is-counted).

#### Performance

| Option | Default | What it does |
|--------|---------|--------------|
| **Enable multithreading** | On | Analyses several repositories at once. |
| **Number of workers** | 10 | How many repositories are analysed simultaneously. Lower it if your server rate-limits you. |
| **Clone timeout (min)** | 15 | Per-repository deadline. A repository that takes longer is skipped and listed in the report rather than stalling the whole scan. `0` disables the deadline. |
| **Working directory for clones** | empty | Where repositories are cloned before counting, then deleted. Leave blank to use the system temp directory. Set it to a disk with free space if large scans fail with `no space left on device`. |

#### Scope

| Option | Shown for | What it does |
|--------|-----------|--------------|
| **Analyze as organization** | GitHub, GitHub Enterprise | On for an organization account, off for a personal account. |
| **Specific project key** | Bitbucket Cloud, Bitbucket Data Center, Azure DevOps, Azure DevOps Server | Limits the scan to one project. |
| **Specific repositories** | all except GitLab and File mode | Limits the scan to a comma-separated list. GitHub, Azure DevOps: repository names. Bitbucket: repository slugs. For GitLab, use the **Group URL slug(s)** field on the main form instead. |

#### Exclusions

Three presets add sets of folder names in one click:

| Preset | Folders excluded |
|--------|------------------|
| **Test directories** | `test`, `tests`, `spec`, `specs`, `e2e`, `testdata`, `fixtures`, `mock`, `mocks`, `integration`, `doc`, `docs` |
| **Vendor & modules** | `vendor`, `node_modules`, `bower_components`, `third_party`, `external` |
| **Build output** | `dist`, `build`, `out`, `target`, `bin`, `coverage` |

> **Test directories** matches SonarQube, which treats a file as test code, and so leaves
> it out of `ncloc`, when any folder on its path is named `doc`, `docs`, `test`, `tests`,
> `mock` or `mocks`.
>
> **Turn a preset off if your repository uses one of these names for code you ship.** A
> folder called `integration/` or `mocks/` holding production code will be skipped, and
> `integration` also matches a folder named `Integration.Something`.

Files are excluded by name too, whether or not you touch the presets:

| Default file name patterns | Excludes |
|----------------------------|----------|
| `*_test.*`, `test_*.*`, `*.test.*`, `*.spec.*`, `*_spec.*`, `*Test.*`, `*Tests.*` | test files, across every language that shares the convention |
| `*.min.*` | minified bundles |
| `*.Designer.*`, `*.g.cs`, `*.generated.*`, `*.pb.go`, `*_pb2.py`, `*.pb.cc`, `*.pb.h` | generated code |

> Generated code is recognised by name, so a generated file named like ordinary source is
> still counted. Add your own pattern under **Exclude file name patterns** if you have one.

And three fields for anything else:

| Field | What it does |
|-------|--------------|
| **Exclude folder keywords** | Skips folders whose name contains the keyword as a whole word, at any depth. Words are split on `-`, `_` and `.`, so `test` matches `integration-test/` and `test_helpers/` but not `protest/` or `latest/`. |
| **Exclude file name patterns** | Skips files whose name matches a glob, e.g. `*_test.go, *.min.js, *.spec.ts`. Matched against the file name only, not the full path. |
| **Exclude extensions** | Skips every file with these extensions regardless of language, e.g. `.css, .html`. |

> Exclusions apply while counting, so excluded files never reach the totals. To drop a
> repository *after* a scan instead, use the checkboxes on the results dashboard (see
> [Refining the results](#refining-the-results)).

---

### Which branch is counted

**GoLC counts exactly one branch per repository.** It never counts several, and never adds
them together. This keeps the total comparable to what SonarQube would report.

Which one depends on the **Analyze default branch only** switch in the UI:

| Setting | Branch counted | Use it when |
|---------|----------------|-------------|
| **On** (default) | the repository's **default** branch | Almost always. Fastest, and matches what SonarQube analyses. |
| **Off** | the **most recently active** branch | Your main line of work is not the default branch. |
| **Off** + *Specific branch name* | that **exact branch**, in every repository | You size a named branch such as `develop` or `release/2025`. |

"Most recently active" means the branch with the most commits in a recent window: the
**last month** on every platform except **Bitbucket Data Center**, which looks back
**five months**.

> **If no branch has commits in that window, GoLC falls back to the default branch.** For
> repositories that have been quiet, turning the switch off therefore changes nothing.
> Use *Specific branch name* if you need a particular branch counted regardless of activity.

---

## Reports

After each run, GoLC writes all reports to a `Results/` folder next to the binary. Click
**View Results** in the browser to open the interactive dashboard, or open the folder
directly. The dashboard has two downloads at the top right:

- **Download PDF**: the report, matching what the dashboard shows. If you left something
  out, the PDF leaves it out too and says so. Otherwise it covers the full scan.
- **Download full results (.zip)**: everything in the `Results/` folder, including the CSV
  files and the PDF of the full scan.

Archived and empty repositories are not counted. **See the N not counted** lists them by name.

| Report | Location | Contents |
|--------|----------|----------|
| Organisation-wide totals | `Results/GlobalReport.{pdf,json}`, `Results/code_lines_by_language.json` | Lines of code per language, largest repository, total repository and branch counts, and a **Top 30 Repositories** table (branch, LOC, share of total, and each repository's top languages) |
| Repository summary | `Results/byfile-report/repository_summary.json`, `Results/byfile-report/csv-report/repository_summary.csv` | Every analysed repository with its code lines, blank lines, comments and total lines, plus its largest languages |
| Per-repository files | `Results/byfile-report/Result_<org>_<repo>_<branch>_byfile.json`, with `.csv` under `csv-report/` and `.pdf` under `pdf-report/` | One row per source file with its line counts |
| Per-repository languages | `Results/bylanguage-report/Result_<org>_<repo>_<branch>.json` | One row per detected language with its line counts |

### Refining the results

Everything below is optional and applies immediately, with no re-scan. The totals, the
languages, each repository's share, the PDF and the CSV all follow.

- **Languages**: switch one off in the **Languages** panel to leave it out of every
  repository. JSON and YAML start switched off, as in SonarQube. To leave a language out of
  one repository only, untick it in the **Repositories** table or on the repository's page.
- **Repositories**: untick one in the **Repositories** table, for example a mirror or a
  vendored dependency dump. At least one has to stay counted.
- **Folders**: click a repository to see its folders with the code lines of each, then
  switch off the ones to leave out. **Put back** counts a folder again.

**Reset to full scan** counts everything again. The full scan's own reports are never
overwritten: reports of a changed selection go to `Results/customized/`. They state what was
left out, so they can be handed to a customer without misleading them. Reports are built
when you download them, so the first download after a change takes a moment.

`repository_summary.csv`/`.json` and `GlobalReport.pdf` list each repository's five largest
languages. Languages left out of the totals are left out of the CSV and JSON rankings too,
and struck through in the PDF.

> A new analysis run clears the selection. To limit a scan *before* it runs, use
> **Specific repositories** or **Specific project key** under [Advanced options](#advanced-options).

---

## Supported Languages

```
Language           | Extensions                               | Single Comments | Multi-line Comments
-------------------+------------------------------------------+-----------------+--------------------
ABAP               | .abap, .ab4, .flow, .asprog              | *, "            |
Apex               | .cls, .trigger, .apex                    | //              | /* */
Azure Res. Manager | .bicep                                   | //              | /* */
C                  | .c, .h                                   | //              | /* */
C++                | .cpp, .cc, .cxx, .hpp, .hh, .hxx, ...    | //              | /* */
C#                 | .cs, .razor                              | //              | /* */
COBOL              | .cbl, .ccp, .cob, .cobol, .cpy           | *               |
CSS                | .css                                     |                 | /* */
CSS                | .scss, .sass, .less                      | //              | /* */
Dart               | .dart                                    | //              | /* */
DataWeave          | .dwl                                     | //              | /* */
Delphi             | .pas, .dpr, .dpk                         | //              | { }, (* *)
Docker             | Dockerfile, Containerfile, ... (below)   | #               |
Flex               | .as                                      | //              | /* */
Go                 | .go                                      | //              | /* */
Gosu               | .gs, .gsx, .gsp                          | //              | /* */
Groovy             | .groovy, .gvy, .gy, .gsh, *Jenkinsfile   | //              | /* */
HTML               | .html, .htm, .cshtml, .vbhtml, ...       |                 | <!-- -->
HTML               | .twig                                    |                 | {# #}, <!-- -->
IPython Notebooks  | .ipynb (code cells only, below)          | #               | """ """, ''' '''
Java               | .java, .jav                              | //              | /* */
JavaScript         | .js, .jsx, .cjs, .mjs                    | //              | /* */
JavaScript         | .vue                                     |                 | <!-- -->
JCL                | .jcl                                     | //*             |
JSON               | .json                                    |                 |
JSP                | .jsp, .jspf, .jspx                       |                 | <%-- --%>, <!-- -->
Kotlin             | .kt, .kts                                | //              | /* */
Objective-C        | .m                                       | //              | /* */
PHP                | .php, .php3, .php4, .php5, .phtml, .inc  | //, #           | /* */
PL/I               | .pli                                     |                 | /* */
PL/SQL             | .sql, .pks, .pkb                         | --              | /* */
PostgreSQL         | .pgsql, .psql                            | --              | /* */
PowerShell         | .ps1, .psm1, .psd1                       | #               | <# #>
Python             | .py                                      | #               | """ """, ''' '''
R                  | .r                                       | #               |
RPG                | .rpg, .rpgle, .sqlrpgle                  | *               |
Ruby               | .rb                                      | #               | =begin =end
Rust               | .rs                                      | //              | /* */
Scala              | .scala                                   | //              | /* */
Shell              | .sh, .bash                               | #               |
Swift              | .swift                                   | //              | /* */
Terraform          | .tf                                      | #, //           | /* */
T-SQL              | .tsql                                    | --              | /* */
TypeScript         | .ts, .tsx, .cts, .mts                    | //              | /* */
Vb                 | .bas, .frm, .ctl  (VB6)                  | '               |
VB.NET             | .vb                                      | '               |
XML                | .xml, .xsd, .xsl, .config                |                 | <!-- -->
YAML               | .yaml, .yml                              | #               |
```

> **Languages are named and grouped as in SonarQube.** Every `.h` file counts as C, even in
> a C++ project, Scss, Sass and Less count as CSS, and Vue counts as JavaScript. A language
> listed twice has files with different comment syntax. The exception is
> infrastructure-as-code in YAML or JSON (Kubernetes, GitHub Actions, CloudFormation, ...):
> SonarQube shows it as YAML or JSON, while GoLC names each kind so that it stays in the
> total when plain YAML and JSON are left out.
>
> **Extensions match regardless of case**, as in SonarQube: `Main.PY` counts as Python and
> `c.PGSQL` as PostgreSQL. Exact file names such as `Dockerfile` and `Jenkinsfile` keep
> their case, so `DOCKERFILE` is not counted. The extension lists follow SonarQube's
> default file suffixes, so a file SonarQube leaves out by default (`.zsh`, `.mm`, ...) is
> left out here too.
>
> **Docker files are matched by name.** `Dockerfile`, `dockerfile`, `Containerfile` and
> `containerfile` count, as do variants that add a `.`, `-` or `_` suffix
> (`Dockerfile.prod`, `Dockerfile-dev`) and files ending in `.dockerfile` or
> `.containerfile`, the same files SonarQube counts.
>
> **Notebooks count only their code cells.** A `.ipynb` file is JSON; GoLC counts the
> lines in its code cells, as SonarQube does, and nothing for markdown, outputs or a
> notebook in a language other than Python.
>
> **R Markdown (`.Rmd`) is not counted**, because SonarQube reports no lines of code for
> it either.
>
> **Jenkins pipelines count as Groovy**: `Jenkinsfile` and names ending in it with no dot,
> such as `myJenkinsfile` or `release-Jenkinsfile`. As in SonarQube, `build.Jenkinsfile`
> and `Jenkinsfile.prod` are not counted.
>
> **`.as` files are reported as Flex**, the only ActionScript language SonarQube has.

---

## Execution Log

GoLC writes two logs to a `Logs/` folder next to the binary. Both are recreated on each run.

| File | Contains |
|------|----------|
| `Logs/Logs.log` | The same messages shown in the UI: authentication errors, rate limits, skipped repositories. |
| `Logs/debug.log` | Everything above plus per-repository detail. Click **Download Debug Log** on the progress screen to save it. |

Start with `Logs.log`. Send `debug.log` if you report a problem.

---

## Troubleshooting

### "Apple could not verify" message
When starting the app on MacOS you may get `Apple could not verify golc-launcher is free of malware that may harm your Mac or compromise your privacy.` message. To go around it, run:

```
xattr -cr /path/to/golc-launcher
xattr -cr /path/to/ResultsAll
```

---

## License

Copyright 2024 SonarSource.

Licensed under the [GNU Lesser General Public License, Version 3.0](https://spdx.org/licenses/LGPL-3.0-only.html). See [LICENSE](LICENSE), and [NOTICE.txt](NOTICE.txt) for the notice covering code first released under the MIT License.

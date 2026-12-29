![Static Badge](https://img.shields.io/badge/Go-v1.25-blue:)
[![Quality Gate Status](https://sonarcloud.io/api/project_badges/measure?project=sonar-solutions_sonar-golc&metric=alert_status)](https://sonarcloud.io/summary/new_code?id=sonar-solutions_sonar-golc)
[![Lines of Code](https://sonarcloud.io/api/project_badges/measure?project=sonar-solutions_sonar-golc&metric=ncloc)](https://sonarcloud.io/summary/new_code?id=sonar-solutions_sonar-golc)

# GoLC: Go Line Counter

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="imgs/Logob-reversed.png">
  <img src="imgs/Logob.png" alt="GoLC logo" width="300">
</picture>

**GoLC** counts physical lines of source code across all programming languages supported by [SonarQube](https://www.sonarsource.com/knowledge/languages/), without running a full Sonar analysis.

It connects to your DevOps platform, counts one branch per repository, and presents the results in an interactive web dashboard with a PDF report and a CSV of every repository.

**Supported platforms:** GitHub.com · GitHub Enterprise Server · GitHub Enterprise Cloud (including data residency) · GitLab Cloud · GitLab Self-Managed · Bitbucket Cloud · Bitbucket Data Center · Azure DevOps Services · Azure DevOps Server · Local files/directories

---

## Table of Contents

- [Quick Start](#quick-start)
  - [Run the downloaded app](#run-the-downloaded-app)
  - [Run with Docker](#run-with-docker)
- [Configuration](#configuration)
  - [Required token permissions](#required-token-permissions)
    - [Azure DevOps Server](#azure-devops-server)
  - [Optional settings](#optional-settings)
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

1. **Choose your platform** on the left.
2. **Fill in the connection**: token, organization, and any other field shown. The ⓘ next to **Access token** says what the token needs.
3. **Start scan**: the page lists each repository in progress, the step it is on (cloning, counting or reporting) and for how long.
4. **View results**: opens the results dashboard when the scan is done.

> **Ports are managed automatically.** If the default port is in use, GoLC picks the next free one. The actual URL is always printed on startup.

### Run with Docker

Each release is also published as a container image for `linux/amd64` and `linux/arm64`:

```
docker run --rm -p 8091:8091 -p 8090:8090 ghcr.io/sonar-solutions/sonar-golc:latest
```

Open `http://localhost:8091` and continue from step 1 above. Replace `latest` with a release tag (for example `V2.4`) to pin a version.

If a port is already in use on your machine, change the number before the colon. The container can't see which host port you picked for the results dashboard, so tell it with `GOLC_RESULTS_PUBLIC_PORT`, or "View results" will open the wrong port:

```
docker run --rm -p 9091:8091 -p 9090:8090 -e GOLC_RESULTS_PUBLIC_PORT=9090 ghcr.io/sonar-solutions/sonar-golc:latest
```

> **Download your reports before stopping the container.** Nothing is kept after it stops, including your settings and tokens. Download the PDF and the CSV from the results dashboard first.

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
| GitHub / GitHub Enterprise | Classic PAT with `repo`, or fine-grained PAT with Contents: Read · Metadata: Read · Pull requests: Read |
| GitLab | `read_api`, `read_repository` |
| Bitbucket Cloud | API token with scopes: `read:repository:bitbucket`, `read:project:bitbucket`, `read:pullrequest:bitbucket` |
| Bitbucket Data Center | Project: Read · Repository: Read |
| Azure DevOps | Code: Read · Project and Team: Read |
| Azure DevOps Server | Code: Read · Project and Team: Read |

The two pull request permissions are only used to [count pull requests](#pull-requests). Without
them the lines of code are counted all the same.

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
choose **Bitbucket** as the app, and select the three scopes above. Enter your Atlassian
account email in the **Email address** field.

A workspace access token with **Projects: Read**, **Repositories: Read** and **Pull requests: Read** also works:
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

### Optional settings

Open **Optional settings** under the connection fields. The defaults are appropriate for
most scans, and only the fields that apply to your platform are shown.

#### Repositories and branch

| Setting | Shown for | What it does |
|---------|-----------|--------------|
| **Project key** | Bitbucket Cloud, Bitbucket Data Center, Azure DevOps, Azure DevOps Server | Limits the scan to one project. |
| **Repositories** | all except GitLab and local folders | Limits the scan to a comma-separated list. GitHub, Azure DevOps: repository names. Bitbucket: repository slugs. For GitLab, use the **Groups** connection field instead. |
| **Branch** | all except local folders | Which branch is counted. See [Which branch is counted](#which-branch-is-counted). |

#### What to leave out

Four groups are left out by default. Choose **Count** to include one:

| Group | Folders | Files |
|-------|---------|-------|
| **Tests and docs** | `test`, `tests`, `spec`, `specs`, `e2e`, `testdata`, `fixtures`, `mock`, `mocks`, `integration`, `doc`, `docs` | `*_test.*`, `test_*.*`, `*.test.*`, `*.spec.*`, `*_spec.*`, `*Test.*`, `*Tests.*` |
| **Third-party code** | `vendor`, `node_modules`, `bower_components`, `third_party`, `external` | |
| **Build output** | `dist`, `build`, `out`, `target`, `bin`, `coverage` | |
| **Generated files** | | `*.min.*`, `*.Designer.*`, `*.g.cs`, `*.generated.*`, `*.pb.go`, `*_pb2.py`, `*.pb.cc`, `*.pb.h` |

> **Tests and docs** matches SonarQube, which treats a file as test code, and so leaves
> it out of `ncloc`, when any folder on its path is named `doc`, `docs`, `test`, `tests`,
> `mock` or `mocks`.
>
> **Choose Count if your repository uses one of these names for code you ship.** A
> folder called `integration/` or `mocks/` holding production code will be skipped, and
> `integration` also matches a folder named `Integration.Something`.
>
> Generated code is recognised by name, so a generated file named like ordinary source is
> still counted. Add your own pattern under **Other file names** if you have one. Minified
> JavaScript and CSS are never counted.

And three fields for anything else:

| Field | What it does |
|-------|--------------|
| **Other folders** | Skips folders whose name contains the keyword as a whole word, at any depth. Words are split on `-`, `_` and `.`, so `test` matches `integration-test/` and `test_helpers/` but not `protest/` or `latest/`. |
| **Other file names** | Skips files whose name matches a glob, e.g. `*_test.go, *.min.js, *.spec.ts`. Matched against the file name only, not the full path. |
| **Extensions** | Skips every file with these extensions regardless of language, e.g. `.css, .html`. |

> Exclusions apply while counting, so excluded files never reach the totals. To drop a
> repository *after* a scan instead, use the checkboxes on the results dashboard (see
> [Refining the results](#refining-the-results)).

#### Pull requests

**Count the pull requests opened in the last 12 full months** is on by default for every platform. See
[Pull requests](#pull-requests) for what is counted. Switch it off if you only need lines of code.

#### Speed and disk space

| Setting | Default | What it does |
|---------|---------|--------------|
| **Repositories at once** | 10 | How many repositories are analysed at the same time. Lower it if your server rate-limits you. |
| **Clone time limit, minutes** | 15 | A repository that takes longer to clone is skipped and listed in the results rather than stalling the whole scan. `0` means no limit. |
| **Folder for clones** | system temp folder | Where repositories are cloned before counting, then deleted. Set it to a disk with free space if large scans fail with `no space left on device`. |

---

### Which branch is counted

**GoLC counts exactly one branch per repository.** It never counts several, and never adds
them together. This keeps the total comparable to what SonarQube would report.

Which one depends on **Branch** under [Optional settings](#optional-settings):

| Setting | Branch counted | Use it when |
|---------|----------------|-------------|
| **Default branch** (default) | the repository's **default** branch | Almost always. Fastest, and matches what SonarQube analyses. |
| **A branch you name** | that **exact branch**, in every repository | You size a named branch such as `develop` or `release/2025`. |

With **A branch you name**, you also choose what happens to a repository that does not have
that branch:

| If a repository doesn't have this branch | What happens |
|------------------------------------------|--------------|
| **Count its default branch** (default) | The repository stays in the total, counted on its default branch. |
| **Skip the repository** | The repository is left out of the total. |

The name must match exactly: `release` does not match `release/2025`. Either way, the
dashboard and the PDF list the repositories that did not have the branch.

If a repository has no default branch, GoLC counts `main`, then `master`, then the first
branch the platform lists.

---

## Reports

Click **View results** in the browser to open the interactive dashboard. It has two
downloads at the top right, and both match what the dashboard shows. If you left something
out, their totals leave it out too. Otherwise they cover the full scan.

| Download | Contents |
|----------|----------|
| **Download PDF** | The report: lines of code per language, the largest repository, repository and branch counts, the pull requests opened per month, and a **Top 30 Repositories** table (branch, lines of code, share of the total, and top languages) |
| **Download CSV** | Every repository, one per row: organization, project, repository, branch, lines of code, blank lines, comments, total lines, its five largest languages, and its pull requests |

In the CSV, **Project** is the project on Azure DevOps and Bitbucket, and the subgroup on
GitLab. It is empty on GitHub, which has no such level.

Archived and empty repositories are not counted. **See the N not counted** lists them by name.

If GoLC cannot list a project or group, or cannot read a repository, the scan continues with
the rest. The dashboard and the PDF then name what is missing from the total, with the reason.

Both files are named after the organization and the day of the scan, for example
`GoLC_my-org_2026-12-29_full-scan.pdf` and `GoLC_my-org_2026-12-29_full-scan_repositories.csv`.
A scan without an organization is named after the platform.

The scan also saves both for the full scan in the `Results/` folder next to the binary.
Nothing you leave out on the dashboard changes those two. The JSON files beside them are what
the dashboard reads: `GlobalReport.json` for the totals, `byfile-report/` for each
repository's files and `bylanguage-report/` for its languages.

### Pull requests

GoLC also counts the pull requests (merge requests on GitLab) opened in each repository in the
last 12 full calendar months. The current month is left out because it is not over. The
dashboard shows the monthly average, a chart of the 12 months and the average of each repository.

- **Counted:** every pull request opened in the period, whatever became of it: open, merged,
  closed or still a draft.
- **Not counted:** the ones opened by bots. **See the N not counted** lists the bots. Only
  accounts the platform marks as bots or applications are recognized, so a bot that signs in
  as an ordinary user is counted.
- **Not available:** the pull requests of a repository could not be read, and the dashboard says
  why. It is never shown as zero, and the total is marked as incomplete.

Counting runs beside the clones, or after them on Bitbucket Data Center, and sends few requests:
many repositories are asked about at once where the platform allows it. If the platform refuses more
requests, GoLC stops counting pull requests instead of waiting, and the lines of code are not
affected.

On Bitbucket Cloud, repositories without changes in the period are not asked about, so a pull
request opened there from an older branch or a fork is missed until it is merged.

### Refining the results

Everything below is optional and applies immediately, with no re-scan. The totals, the
languages, the pull requests, each repository's share, the PDF and the CSV all follow.

- **Languages**: switch one off in the **Languages** panel to leave it out of every
  repository. JSON and YAML start switched off, as in SonarQube. To leave a language out of
  one repository only, untick it in the **Repositories** table or on the repository's page.
- **Repositories**: untick one in the **Repositories** table, for example a mirror or a
  vendored dependency dump. At least one has to stay counted.
- **Folders**: click a repository to see its folders with the code lines of each, then
  switch off the ones to leave out. **Put back** counts a folder again.

**Reset to full scan** counts everything again.

While anything is left out, the names of the downloads say `selection` instead of
`full-scan`, for example `GoLC_my-org_2026-12-29_selection.pdf`. The PDF of a selection
states everything that was left out, so it can be handed to a customer without misleading
them. The CSV lists the repositories you unticked below its totals, marked `DESELECTED`, and
shows only counted languages.

> A new analysis run clears the selection. To limit a scan *before* it runs, use
> **Repositories** or **Project key** under [Optional settings](#optional-settings).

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
COBOL              | .cbl, .ccp, .cob, .cobol, .cpy           | *, / (column 7) |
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
Kotlin             | .kt                                      | //              | /* */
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
> **Python docstrings are comments**, as in SonarQube. Any other triple-quoted string is
> code, blank lines inside it included.
>
> **COBOL is read by column**, as in SonarQube: `*` or `/` in column 7 marks a comment, and
> columns 1-6 and 73-80 are ignored. `COPY` statements and listing commands such as `EJECT`
> are not counted. Source in free format is recognised and counted without columns.
>
> **YAML is recognised by SonarQube's own rules.** One top-level `trigger`, `variables`,
> `pool`, `steps`, `stages`, `parameters`, `pr` or `resources` key is enough for a file to
> count as Azure Pipelines, templates included. An `action.yml` counts as GitHub Actions, and
> the files of a Helm chart as Kubernetes. A CloudFormation template needs its
> `AWSTemplateFormatVersion` key. In folders whose name starts with a dot, except `.github`,
> only GitHub Actions files count.
>
> **Some files share an extension with a language but hold none of it**, and SonarQube counts
> no lines for them: PHP files with no `<?php` tag (often `.inc` files of another language)
> and Visual Basic 6 classes, whose `.cls` belongs to Apex. GoLC leaves them out too.
>
> **R Markdown (`.Rmd`) and Kotlin scripts (`.kts`, such as `build.gradle.kts`) are not
> counted**, because SonarQube reports no lines of code for them either.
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
| `Logs/debug.log` | Everything above plus per-repository detail. Click **Download debug log** when the scan ends to save it. |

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

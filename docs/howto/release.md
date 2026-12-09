# How to cut a release

A release is a version tag `vX.Y.Z`, a GitHub release with its notes, and the container image
`ghcr.io/<owner>/grepdocs` tagged with that version. All three come from merging one PR.

How it works:

1. On every push to `main`, the **Release** workflow (`.github/workflows/release.yml`) runs
   [release-please](https://github.com/googleapis/release-please). It reads the conventional
   commits since the last release and keeps one PR open, titled `chore: release X.Y.Z`, which
   sets the next version in `.release-please-manifest.json` and `GREPDOCS_VERSION` in
   `deploy/.env.example` (`extra-files` in `release-please-config.json`), and adds its section to
   `CHANGELOG.md`.
2. Merging that PR makes the next run tag the merge commit `vX.Y.Z` and create the GitHub release,
   with the PR's changelog section as its notes.
3. The tag starts the **Image** workflow (`.github/workflows/image.yml`), which builds, scans and
   smoke-tests the image like on any push, then pushes it tagged `X.Y.Z`, `X.Y` and `latest`,
   signed with cosign and with an SBOM attached. The binary inside reports `X.Y.Z`. Last, it adds a
   "Container image" section to the GitHub release: the pull command, the digest and the
   `cosign verify` command.

The GitHub release appears a few minutes before its image: wait for the Image run on the tag to
finish, and the "Container image" section to appear, before announcing a release.

## Versions

Semantic versioning, starting at `0.1.0`. The commit types since the last release decide the
bump:

| Commits since the last release | Before 1.0 | From 1.0 |
| --- | --- | --- |
| A breaking change: `feat!:`, `fix!:`, or a `BREAKING CHANGE:` footer | minor (`0.1.3` → `0.2.0`) | major |
| A `feat:` | patch (`0.1.3` → `0.1.4`) | minor |
| A `fix:` or `perf:` | patch | patch |
| Only `docs:`, `chore:`, `ci:`, `refactor:`, `test:`, `build:` | no release PR | no release PR |

So before 1.0, the image tag `0.1` moves only to versions without breaking changes, and an operator
can pin it. A breaking change is one an operator or API client must act on: a renamed or removed
setting, an API contract change, a manual upgrade step. Say what to do in the commit body or the
`BREAKING CHANGE:` footer: it becomes the release notes' upgrade instructions.

`CHANGELOG.md` lists `feat`, `fix`, `perf` and `revert` commits, with breaking changes in their own
section. The other types are left out.

## One-time setup

### 1. Create the release GitHub App

release-please cannot use the workflow's `GITHUB_TOKEN` (why: `docs/agents/ci.md`, "Release
workflow rules"). A GitHub App owned by you, installed only on this repository, gives it a
short-lived token instead.

This app is separate from the GrepDocs GitHub App users link their accounts with
(`docs/howto/setup-github-app.md`): never reuse that one here.

1. Open <https://github.com/settings/apps> and click **New GitHub App**.
2. Fill in the form:

   | Field | Value |
   | --- | --- |
   | GitHub App name | e.g. `grepdocs-release` (unique on GitHub) |
   | Homepage URL | The repository URL |
   | Callback URL | Empty |
   | Webhook → Active | **Unchecked** |
   | Where can this GitHub App be installed? | **Only on this account** |

3. Under **Repository permissions**, set only:

   | Permission | Access | Why |
   | --- | --- | --- |
   | Contents | Read and write | the release branch, the tag and the GitHub release |
   | Pull requests | Read and write | open and update the release PR |
   | Issues | Read and write | the release PR's labels (`autorelease: pending`, `autorelease: tagged`) |
   | Metadata | Read-only | set automatically |

4. Click **Create GitHub App**. On the app's page, note the **Client ID**, then under
   **Private keys** click **Generate a private key**, which downloads a `.pem` file.
5. Click **Install App**, choose your account, select **Only select repositories** and pick this
   repository.

### 2. Give the workflow the app's credentials

In the repository's Settings → Secrets and variables → Actions, or with `gh`:

```bash
gh variable set RELEASE_APP_CLIENT_ID --body "<client ID>"
gh secret set RELEASE_APP_PRIVATE_KEY < path/to/the-key.pem
```

Then delete the downloaded `.pem`: GitHub keeps the secret, and a new key can be generated on the
app's page at any time (delete the old one there when you rotate it).

### 3. Protect the release tags

Pushing a `v*` tag publishes an image tagged `latest`, so only you and the app should be able to
create one. In Settings → Rules → Rulesets, click **New ruleset → New tag ruleset**:

- Enforcement status: **Active**
- Bypass list: **Repository admin** and the release app
- Target tags: **Include by pattern** `v*`
- Rules: **Restrict creations**, **Restrict updates**, **Restrict deletions**

### 4. Make the image public, once

GHCR creates a new package private: after the first push of the image (any push to `main`
publishes one), set its visibility to public in the package's settings, as `docs/agents/ci.md`
says.

## Cutting a release

1. Open the `chore: release X.Y.Z` PR. Check the version and the changelog section in its
   description and in `CHANGELOG.md`, especially the breaking changes and their upgrade
   instructions.
2. Wait for its checks, then merge it.
3. Watch the Release run on `main` create the tag and the GitHub release, then the Image run on
   the tag publish the image.
4. Check the published image:

   ```bash
   docker run --rm ghcr.io/<owner>/grepdocs:X.Y.Z version   # grepdocs X.Y.Z (<commit>)
   ```

   The release's "Container image" section, and the Image run's `push` job summary, give the
   `cosign verify` command for its digest; the certificate identity is the Image workflow on
   `refs/tags/vX.Y.Z`.

To change a release's notes after the fact, edit the GitHub release (`gh release edit vX.Y.Z
--notes-file notes.md`), keeping the "Container image" section and the
`<!-- image.yml: container image -->` comment above it: re-running the Image workflow's
`release-notes` job rewrites everything after that comment. The release PR is regenerated on every
push to `main`, so hand edits to it survive only if nothing else lands before it is merged.

### The first release

The notes of `0.1.0` start after `bootstrap-sha` in `release-please-config.json`, the commit the
release workflow landed on, rather than listing the whole development history. Once `v0.1.0` is
out, replace the generated part of its GitHub release notes with a short summary of what an
operator gets, pointing to the self-hosting guide, and keep the "Container image" section.

## Forcing a version

To release a version other than the one release-please computes (for example `1.0.0`), add a
footer to a commit that lands on `main` through a PR:

```text
chore: prepare the 1.0.0 release

Release-As: 1.0.0
```

The next release PR proposes that version.

## Testing the image's release path

A pre-release tag runs the Image workflow's release path without creating a GitHub release or
moving `latest`:

```bash
git tag v0.1.0-rc.1 origin/main
git push origin v0.1.0-rc.1
```

It publishes only `0.1.0-rc.1`, with no `0.1` and no `latest`, and `version` prints `0.1.0-rc.1`.
With no GitHub release for the tag, the `release-notes` job has nothing to edit and says so.
Delete the image version from the package's settings afterwards if you don't want to keep it.

# Release automation

Tag pushes matching the existing SemVer release format build five archives (Linux and macOS), verify their contents, create `SHA256SUMS`, and publish a GitHub release. Pull requests that touch the release inputs run the release workflow's tests and builds without publishing.

## Immutable releases

The [release workflow](../.github/workflows/release.yml) passes all five
archives and `SHA256SUMS` to a single `gh release create` command with
`--verify-tag` and `--generate-notes`. GitHub CLI creates a draft, uploads
the files, then publishes the release. Leave the draft untouched while the
workflow runs. GitHub locks the tag and assets at publication. The setting
does not apply retroactively to `v0.1.0`.

### Recover from an interrupted release

Wait for the workflow to finish, then check the exact tag in GitHub Releases.
A failed run may already have published the release.

- **Published** — Retry only failed downstream jobs such as Homebrew. To
  correct an archive or checksum, commit the fix and push a new version tag.
  Identify the affected version in the new release notes.
- **Unpublished** — If the failed run left an incomplete draft, discard only
  that draft and keep the tag. The workflow rejects an existing release.
  Once no release exists for the tag, resolve the failure and rerun all jobs
  of the original tag push. This rebuilds the archives even after the one-day
  artifact retention period expires.

### Verify publication

From a sigtap checkout, set `tag` to the published tag including the leading
`v`, then run

```sh
gh api "repos/{owner}/{repo}/releases/tags/$tag" \
  --jq '{immutable, assets: [.assets[].name]}'
gh release verify "$tag"
```

Confirm that `immutable` is true, the assets include all five
[release archives](../README.md#release-archives) and `SHA256SUMS`, and the
release attestation verifies successfully. For a plain `vX.Y.Z` tag, also
confirm that the Homebrew job opened the expected Formula update PR.

## Homebrew

The tap registered v0.1.0 in [homebrew-tap#18](https://github.com/zaubermaerchen/homebrew-tap/pull/18).
After a successful release for a plain `vX.Y.Z` tag, the Homebrew job calls the
tap's shared workflow to propose a Formula update by pull request. Review the
Linux and macOS checks before merging it. Pull requests, prerelease tags and
tags with build metadata skip the Homebrew job.

Before publishing the next stable tag, configure the repository variable
`HOMEBREW_TAP_APP_ID` and Actions secret `HOMEBREW_TAP_APP_PRIVATE_KEY`
for the existing tap GitHub App. When updating the shared workflow, pin
`uses` and `automation-ref` to the same reviewed tap commit.

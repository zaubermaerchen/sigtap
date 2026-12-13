# Release automation

Tag pushes matching the existing SemVer release format build five archives (Linux and macOS), verify their contents, create `SHA256SUMS`, and publish a GitHub release. Pull requests that touch the release inputs run the release workflow's tests and builds without publishing.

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

# Release automation

Tag pushes matching the existing SemVer release format build five archives (Linux and macOS), verify their contents, create `SHA256SUMS`, and publish a GitHub release. Pull requests that touch the release inputs run the release workflow's tests and builds without publishing.

## Homebrew

Homebrew automation is not enabled yet. The tap's shared workflow updates an existing formula only, so sigtap is registered in the following order (see [homebrew-tap#16](https://github.com/zaubermaerchen/homebrew-tap/issues/16)):

1. Publish the first stable release (`vX.Y.Z`) from this workflow, without a Homebrew job.
2. Add `Formula/sigtap.rb` to `zaubermaerchen/homebrew-tap` using that release's archive URLs and `SHA256SUMS`, and allow `sigtap` in the tap's shared workflow and updater.
3. Add a caller job to this workflow, as in the other tools, that pins the shared workflow and `automation-ref` to the same reviewed tap commit, and configure the repository variable `HOMEBREW_TAP_APP_ID` and the Actions secret `HOMEBREW_TAP_APP_PRIVATE_KEY`.
4. From the next stable release on, the shared workflow opens a reviewable formula update PR in the tap.

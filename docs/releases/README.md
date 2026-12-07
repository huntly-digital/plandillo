# Releases

Pushing a tag `vX.Y.Z` runs `.github/workflows/release.yml`: GoReleaser publishes the server and plandillo-cli binaries with checksums, and `publish-image.yml` pushes the Docker image as `:X.Y.Z`, `:X.Y` and `:latest`. When `docs/releases/vX.Y.Z.md` exists, it becomes the release notes. Without it, GoReleaser writes the changelog from commit subjects. A tag with a suffix such as `-rc.1` publishes a GitHub pre-release and an image tagged with that version only, without `:latest` or `:X.Y`. The `desktop-macos` job builds the macOS app and, when the five `MACOS_*` secrets are set (`MACOS_SIGN_P12` and `MACOS_NOTARY_KEY` hold the base64 of the `.p12` and `.p8` files, as GoReleaser expects), uploads `Plandillo-macos.zip` and `desktop-checksums.txt` to the same release with an attestation; without them the ad-hoc signed bundle stays a workflow artifact. The installed app updates itself from those two files, found by name (`internal/desktop/update.go`), so keep the names.

## Rehearse a release config change

`goreleaser check` only validates the YAML. Template functions and token fields are evaluated at publish time, so v1.0.1 (`function "envOrDefault" not defined`) and v1.0.2 (`function "isEnvSet" not defined` in the tap token, which takes only a single `{{ .Env.NAME }}`) passed it and failed on the tag. The rehearsal runs the publish steps locally:

```sh
make release-rehearsal                                  # the working-tree .goreleaser.yaml
git show v1.0.2:.goreleaser.yaml > /tmp/old.yaml
make release-rehearsal CONFIG=/tmp/old.yaml             # any other config file
```

`scripts/release-rehearsal.sh` clones the committed `HEAD` into a temporary directory, tags it `v9.9.9-rc.1` and then `v9.9.9` there (this repository gets no tags), starts `scripts/fakegithub` on `127.0.0.1` and runs `goreleaser release --clean --skip=docker,sign` with GoReleaser v2.20.3 (installed into `bin/` on the first run; set `GORELEASER` to use another binary of that version). A temporary copy of the config points `github_urls` at the fake API; the real file is never edited. Tokens are dummies, and the `MACOS_*` secrets are unset, so notarization stays disabled through its own template. It fails when GoReleaser fails, when the pre-release pushes the cask to the tap, or when the stable tag does not push `Casks/plandillo-cli.rb` with its version. Expect about two minutes; the first run also builds GoReleaser.

It covers the builds, archives, checksums, release notes, the GitHub release with its uploads and the Homebrew cask commit, with every template evaluated as in CI. It does not cover:

- real token permissions: whether `HOMEBREW_TAP_GITHUB_TOKEN` can write to `huntly-digital/homebrew-tap`, or `GITHUB_TOKEN` can create the release;
- `brew install` of the cask, signing and notarization with the Developer ID secrets;
- the Docker image (`publish-image.yml`), the embedded UI (the rehearsal does not run `make web`), uncommitted code (only the config can come from the working tree);
- the `desktop-macos` job of `release.yml` (the app build, its signing, notarization and upload): a plain workflow job on a macOS runner, outside GoReleaser.

Never claim that a change to `.goreleaser.yaml` or the release workflow is verified without running the rehearsal on it and reading its `OK:` line. CI runs it (`release-rehearsal.yml`) when the config, the rehearsal files or `release.yml` change. Keep the GoReleaser version the same in `release.yml`, `ci.yml`, `release-rehearsal.yml` and the script; the script stops when `release.yml` differs.

## Write the next release

1. Copy the template below to `docs/releases/vX.Y.Z.md`, in English. Check every claim against the code or the docs and leave out anything you cannot point to.
2. Banner (optional): copy `v1.0.0-banner.html` to `vX.Y.Z-banner.html` and change the tag line. Render it from this folder and look at the PNG before committing:

   ```sh
   "/Applications/Google Chrome.app/Contents/MacOS/Google Chrome" --headless --hide-scrollbars \
     --screenshot=vX.Y.Z-banner.png --window-size=1280,560 vX.Y.Z-banner.html
   ```

3. Release bodies on GitHub need absolute URLs: point images at `https://raw.githubusercontent.com/huntly-digital/plandillo/vX.Y.Z/...`, pinned to the tag.
4. Commit the notes and the banner on `main`, let CI pass, then tag the same commit:

   ```sh
   git tag -a vX.Y.Z -m "vX.Y.Z" && git push origin vX.Y.Z
   ```

To try a real release, push `vX.Y.Z-rc.1` first (it publishes a GitHub pre-release; the tap is skipped). It uses `docs/releases/vX.Y.Z-rc.1.md` if that file exists and the generated changelog otherwise. Delete the pre-release and its tag once the real release is out, if you want a clean list.

## Template

```markdown
<p align="center">
  <img src="https://raw.githubusercontent.com/huntly-digital/plandillo/vX.Y.Z/docs/releases/vX.Y.Z-banner.png" alt="Plandillo vX.Y.Z" width="840">
</p>

One paragraph: what this release gives the user and who should upgrade.

## Highlights

- **Feature in a few words.** What it does and where to find it.

## Install

The `docker run` command with `ghcr.io/huntly-digital/plandillo:latest`, plus links to the binaries and the hosting guide.

## Upgrade

The update command, anything to do before or after it (migrations, backups, plandillo-cli and skills).

## Known limits

- What does not work yet or needs care.

**Full changelog:** https://github.com/huntly-digital/plandillo/compare/vPREVIOUS...vX.Y.Z
```

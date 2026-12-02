# Releases

Pushing a tag `vX.Y.Z` runs `.github/workflows/release.yml`: GoReleaser publishes the server and plandillo-cli binaries with checksums, and `publish-image.yml` pushes the Docker image as `:X.Y.Z`, `:X.Y` and `:latest`. When `docs/releases/vX.Y.Z.md` exists, it becomes the release notes. Without it, GoReleaser writes the changelog from commit subjects. A tag with a suffix such as `-rc.1` publishes a GitHub pre-release and an image tagged with that version only, without `:latest` or `:X.Y`.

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

To rehearse, push `vX.Y.Z-rc.1` first. It uses `docs/releases/vX.Y.Z-rc.1.md` if that file exists and the generated changelog otherwise. Delete the pre-release and its tag once the real release is out, if you want a clean list.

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

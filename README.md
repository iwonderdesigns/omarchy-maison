# omarchy-maison

Save an [Omarchy](https://omarchy.org) setup to a file or a GitHub repo, and load it on another machine.

```bash
maison save setup.maison          # save to a file
maison load setup.maison          # load from a file
maison remote save org/repo       # save to a GitHub repo
maison remote load org/repo       # load from a GitHub repo
maison undo                       # put back the files the last load changed
maison config                     # create a settings file, to change what is saved
```

## Install

Needs Python 3.11 or newer and Git, plus the GitHub CLI (`gh`) for the `remote` commands.

From the latest release, one file that needs nothing else:

```bash
gh release download --repo iwonderdesigns/omarchy-maison --pattern maison --dir ~/.local/bin --clobber
chmod +x ~/.local/bin/maison
```

Or from a clone:

```bash
ln -s "$PWD/maison" ~/.local/bin/maison
```

The other machine needs Omarchy installed first, ideally the same version.

## What gets saved

- **Settings:** Hyprland, the Omarchy bar, dock and theme, terminals, shell, Git, default apps, launchers, and a list of app settings.
- **Apps:** the names of installed packages, AUR packages and VS Code extensions, not the programs themselves.
- **Plugins and themes:** the Git address and commit when a checkout is unmodified and pushed, or the files otherwise.

To change the list, run `maison config` and edit `~/.config/maison/maison.toml`.

Not saved: passwords, sign-ins, browser profiles, SSH keys, logs, caches and backup files. Apps installed outside the package manager aren't installed on the new machine; `load` lists launchers whose program is missing.

## Loading

`load` shows everything it would do, asks first, and backs up what it changes to `~/.local/state/maison/backups`. Files that exist only on the new machine stay as they are.

| Option | Effect |
| --- | --- |
| `--dry-run` | Only show what would change |
| `--diff` | Show the changes inside each file |
| `--no-packages` | Don't install packages or extensions |
| `--include-hardware` | Also load monitor layout, drivers and the Alt/Super swap |
| `--home DIR` | Load into another folder, touching only files |
| `--yes` | Don't ask |

**A setup can run code**: shell files, Hyprland config and plugins all do. Only load one from someone you trust.

`undo` restores files, desktop settings and the theme. It leaves installed packages, extensions and downloaded plugins in place.

## Secrets

`save` stops if a file looks like it holds a token, key or password, and says which line. Use `--skip-flagged` to leave those files out, or list safe ones under `allow_secrets`. The check catches common formats, not everything, so keep the repo private. `remote save` creates private repos, and refuses a public one unless you add `--public`.

## Development

```bash
python3 tests/test_maison.py      # run the tests
scripts/build.sh                  # test, then build dist/maison and its checksum
scripts/release.sh minor --dry-run
scripts/release.sh minor --push   # tag, push and publish a GitHub release
```

`release.sh` takes `patch`, `minor`, `major` or an exact version. It updates the version and `CHANGELOG.md`, builds, commits and tags. Without `--push`, everything stays on your machine.

## License

MIT

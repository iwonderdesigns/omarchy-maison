#!/bin/bash
# Build dist/maison, a single file with the default config inside, and its
# checksum. Runs the tests on the source and again on the built file.
#
# Usage: scripts/build.sh
set -euo pipefail

cd "$(dirname "$0")/.."

python3 tests/test_maison.py

rm -rf dist
mkdir dist
python3 - <<'PY'
import tomllib
from pathlib import Path

config = Path("maison.default.toml").read_text()
tomllib.loads(config)
source = Path("maison").read_text()
marker = "\nDEFAULT_CONFIG = None\n"
if source.count(marker) != 1:
    raise SystemExit("build: can't find where the default config goes in maison")
Path("dist/maison").write_text(source.replace(marker, f"\nDEFAULT_CONFIG = {config!r}\n"))
PY
chmod +x dist/maison

MAISON=dist/maison python3 tests/test_maison.py
(cd dist && sha256sum maison > maison.sha256)
echo "Built dist/maison ($(dist/maison --version))"

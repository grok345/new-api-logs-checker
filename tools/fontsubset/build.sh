#!/usr/bin/env bash
# Rebuilds the embedded fonts of internal/snapshot (Noto Sans SC, SIL OFL 1.1):
# Regular / Bold instances of the variable font, subset to ASCII + Latin-1 +
# GB2312 + a few symbols, gzipped. Requires python3 (creates a venv).
set -euo pipefail
cd "$(dirname "$0")"
work=$(mktemp -d)
python3 -m venv "$work/venv"
"$work/venv/bin/pip" install -q fonttools
curl -sL -o "$work/NotoSansSC.ttf" "https://github.com/google/fonts/raw/main/ofl/notosanssc/NotoSansSC%5Bwght%5D.ttf"
curl -sL -o ../../internal/snapshot/fonts/OFL.txt "https://github.com/google/fonts/raw/main/ofl/notosanssc/OFL.txt"
(cd "$work" && "$work/venv/bin/python" "$OLDPWD/chars.py")
for pair in 400:Regular 700:Bold; do
  w=${pair%%:*}; name=${pair##*:}
  "$work/venv/bin/fonttools" varLib.instancer "$work/NotoSansSC.ttf" wght=$w -o "$work/inst.ttf" -q
  "$work/venv/bin/pyftsubset" "$work/inst.ttf" --text-file="$work/chars.txt" --output-file="$work/sub.ttf" \
    --layout-features='' --no-hinting --desubroutinize --name-IDs='*' \
    --drop-tables+=BASE,STAT,GSUB,GPOS,GDEF,vhea,vmtx,VORG,DSIG
  gzip -9 -c "$work/sub.ttf" > "../../internal/snapshot/fonts/NotoSansSC-$name.ttf.gz"
done
rm -rf "$work"

#!/bin/bash
# Approximate page count: markdown -> HTML (A4, TNR 12) -> Chromium PDF
cd "$(dirname "$0")/.." || exit 1
~/.venvs/procurechain/bin/python -c "
import pypandoc; pypandoc.convert_file('build/report.md','html5',format='markdown',outputfile='build/preview.html',extra_args=['--standalone','--number-sections','--toc','--toc-depth=1','--css=build/print.css','--resource-path=.','--embed-resources'])"
CH=$(ls -d ~/.cache/ms-playwright/chromium-*/chrome-linux*/chrome | tail -1)
"$CH" --headless --no-sandbox --disable-gpu --print-to-pdf=build/preview.pdf --no-pdf-header-footer "file://$PWD/build/preview.html" 2>/dev/null
python3 -c "import re;d=open('build/preview.pdf','rb').read();print('preview pages',len(re.findall(rb'/Type\s*/Page[^s]',d)))"

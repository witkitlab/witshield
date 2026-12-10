from pathlib import Path
import argparse
import hashlib
import re
from fontTools import subset
from fontTools.ttLib import TTFont
from fontTools.varLib.instancer import instantiateVariableFont

here = Path(__file__).resolve().parent
cli = argparse.ArgumentParser(description="Regenerate the local sharing-card font subset")
cli.add_argument("source_font", type=Path)
cli.add_argument("--extra-catalog", type=Path)
args = cli.parse_args()
expected = "a3041811a78c361b1de50f953c805e0244951c21c5bd412f7232ef0d899af0da"
if hashlib.sha256(args.source_font.read_bytes()).hexdigest() != expected:
    raise SystemExit("Source TTF does not match the pinned Noto Sans SC release.")
source = args.source_font
dest = here / "witshield-card.ttf"
card_text = (here.parent / "card.go").read_text()
catalog_text = (here.parent / "catalog.go").read_text()
strings = re.findall(r'"([^"\n]+)"', card_text)
strings += re.findall(r'Title:\s*"([^"\n]+)"', catalog_text)
strings += re.findall(r'"([^"\n]+)"', catalog_text[catalog_text.index("var severityLabel"):])
if args.extra_catalog:
    strings += re.findall(r'Title:\s*"([^"\n]+)"', args.extra_catalog.read_text())
glyphs = set('0123456789, /')
for line in strings:
    if any(ord(c) > 127 for c in line):
        glyphs.update(line)
font = TTFont(source, recalcTimestamp=False)
assert glyphs <= set(map(chr, font.getBestCmap()))
options = subset.Options()
options.hinting = False
options.name_IDs = ['*']
options.name_languages = ['*']
options.layout_features = ['kern']
subsetter = subset.Subsetter(options)
subsetter.populate(unicodes=map(ord, glyphs))
subsetter.subset(font)
font = instantiateVariableFont(font, {'wght': 500}, static=True)
name_table = font['name']
for entry in list(name_table.names):
    if entry.nameID not in (0, 5, 13, 14):
        name_table.removeNames(nameID=entry.nameID)
for platform, encoding, language in ((3, 1, 0x409), (1, 0, 0)):
    for identifier, value in {
        1: 'WitShield Card', 2: 'Regular', 3: 'WitShield Card Regular',
        4: 'WitShield Card Regular', 6: 'WitShieldCard-Regular',
    }.items():
        name_table.setName(value, identifier, platform, encoding, language)
name_table.setName((dest.parent / 'OFL.txt').read_text(), 13, 3, 1, 0x409)
font.save(dest, reorderTables=True)
checked = TTFont(dest)
assert set(map(chr, checked.getBestCmap())) == glyphs
assert 'fvar' not in checked
print(f'{len(glyphs)} codepoints, {dest.stat().st_size} bytes')

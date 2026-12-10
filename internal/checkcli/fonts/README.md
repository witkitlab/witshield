# WitShield Card font

`witshield-card.ttf` is a static weight-500 TrueType subset of Noto Sans SC for the sharing card. It contains the card labels, count symbols and Chinese finding titles. The embedded font uses the family name WitShield Card and retains its copyright and SIL Open Font License 1.1 notices. [License](OFL.txt) · [Pinned source](https://github.com/google/fonts/tree/2894aab31764f10f29c421bdfd2340d3b382d384/ofl/notosanssc)

The standalone binary exposes the full notice with `witshield check --card-license`.

The source TTF SHA-256 is `a3041811a78c361b1de50f953c805e0244951c21c5bd412f7232ef0d899af0da`. The subset is `b87db97e0934f59467b9752c15260a26dfbe067d9492efa10b2590797a43b699`.

When the card labels or the catalog change, regenerate the font with FontTools and run `TestCardFontContainsDisplayGlyphs`. The generator can also include titles from a pending catalog change.

```sh
python3 internal/checkcli/fonts/subset.py '/path/to/NotoSansSC[wght].ttf'
```

# Bundled fonts

The typefaces of the pixel rail look (`design/pixel-rail`), loaded with
`next/font/local` in `src/app/layout.tsx` so that neither the build nor a page
ever requests Google Fonts.

Each file is the variable Latin subset that Google Fonts serves for the family
(`fonts.googleapis.com/css2`, fetched with a browser user agent on 2026-12-05),
copied byte for byte. Each family is distributed under the SIL Open Font
License next to it.

| Local file | Family | Axes in the file | Used as | License |
| --- | --- | --- | --- | --- |
| `bricolage-grotesque.woff2` | Bricolage Grotesque v9 | `opsz` 12–96, `wght` 200–800 | `--font-display` (and `--font-serif`), headings, 600–800 | `bricolagegrotesque-OFL.txt` |
| `onest.woff2` | Onest v11 | `wght` 100–900 | `--font-sans`, reading text, 400–600 | `onest-OFL.txt` |
| `onest-symbols.woff2` | Onest v11, the `math` subset | `wght` 100–900 | `--font-symbols`: the arrows and `≈ ≠ ≤ ≥` of the reading font, by `unicode-range`, never preloaded | `onest-OFL.txt` |
| `pixelify-sans.woff2` | Pixelify Sans v3 | `wght` 400–700 | `--font-pixel`, the pixel voice, 500–700 | `pixelifysans-OFL.txt` |
| `spline-sans-mono.woff2` | Spline Sans Mono v13 | `wght` 300–700 | `--font-mono`, 400–500 | `splinesansmono-OFL.txt` |

Coverage: Basic Latin, Latin-1 and the punctuation block (U+2000–206F), `Œ œ`
and `€`. That is every letter French needs (`à â ç é è ê ë î ï ô ù û ü ÿ œ æ`
and their capitals, `« » ’ … – —`) and every character of
`messages/en.json` and `messages/fr.json`, except `→ ← ≈`, which the Latin
subset leaves out: `onest-symbols.woff2` brings them to the reading font. Not
covered: `Ÿ` and the narrow no-break space (U+202F), which then come from the
system font.

To update a font, take the `latin` file listed by the `css2` API for the family
(one variable file per family), keep its OFL text, check its coverage (FontTools:
`TTFont(path).getBestCmap()`), and run the frontend lint and production build.

## Share images

`next/og` (`ImageResponse`), which draws the share images of the public pages
(`src/lib/share-image.tsx`), cannot read `woff2` nor a variable font. It reads
these two static instances from disk, never from the network:

| Local file | Family | Instance | Used as | License |
| --- | --- | --- | --- | --- |
| `bricolage-grotesque-800.ttf` | Bricolage Grotesque v9 | `opsz` 96, `wght` 800 | the headline of a share image | `bricolagegrotesque-OFL.txt` |
| `pixelify-sans-600.ttf` | Pixelify Sans v3 | `wght` 600 | its pixel word, its tag and the site's address | `pixelifysans-OFL.txt` |

Each is the TrueType file the same `css2` API serves for that instance to a
client that does not announce `woff2` support
(`family=Bricolage+Grotesque:opsz,wght@96,800` and
`family=Pixelify+Sans:wght@600`, fetched with curl's own user agent on
2026-12-06), copied byte for byte. They cover Latin and Latin Extended: every
character of the headlines in both languages. No page loads them.

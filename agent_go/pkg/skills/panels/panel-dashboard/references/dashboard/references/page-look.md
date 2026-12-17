# Page look: AgentWorks

Optional reference for pages intentionally matching the app. A server can supply its own brand reference. Neither is required. Choose a complete palette, with text and background defined together.

## Optional app colours

For an adaptive app palette, use these HSL variables with fallbacks outside the viewer. To react to the host preference explicitly, read `window.report.theme` on ready and on `report:theme`. The viewer does not set page classes or data-theme.

| Role | Variable | Dark fallback | Light fallback |
| --- | --- | --- | --- |
| Page | `hsl(var(--background))` | `#121418` | `#f6f7f8` |
| Cards, panels | `hsl(var(--card))` | `#1a1d21` | `#ffffff` |
| Text | `hsl(var(--foreground))` | `#e4e7ec` | `#21242b` |
| Quiet text, labels | `hsl(var(--muted-foreground))` | `#a1a5ae` | `#5d636f` |
| Lines, borders | `hsl(var(--border))` | `#2f3237` | `#dcdfe4` |
| Accent (buttons, links, key numbers) | `hsl(var(--primary))` | `#4a85f0` | `#2563eb` |
| Charts, in order | `hsl(var(--chart-1))` … `hsl(var(--chart-5))` | blue, green, amber, purple, red | same |

One accent colour. Green, amber and red only for good, warning and bad.

## Font

`system-ui, -apple-system, "Segoe UI", Inter, sans-serif`; numbers with `font-variant-numeric:
tabular-nums`; code in `"JetBrains Mono", Menlo, monospace`. Compact UI 14–15px; reading text 16–18px, headings weight 600.

## Shape

8px corners, 1px lines, light shadows at most. 16–24px padding, 12–16px between cards. Pages
work at phone width.

## Notes

- Lead with the main number or decision; put the unit and period beside every number.
- Short headings in plain words.
- No logo unless the server's look gives one.

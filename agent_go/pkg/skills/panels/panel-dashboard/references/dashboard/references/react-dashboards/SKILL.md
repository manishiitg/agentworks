# React dashboards · connect evidence to action

Read [authoring](../authoring.md) for managed TSX, loadData, the catalog and permitted actions. Inspect the actual fields, dates, units and missing values. Decide what decision the user can make, how often they return and which record they need next.

For a backlog, lead with the count past deadline and its change over a comparable period. Plot age by queue, then show the oldest actionable records. Selecting a queue filters the count, chart and table together. Show the scope, freshness and how to clear it. If deadlines are unavailable, name the gap instead of inventing a metric.

- Pick the right working surface: a sortable list for triage, aligned bars for comparison, a line for change. Use a shared baseline for bars and direct labels where possible. Show exact values without hover. Avoid equal-sized KPI tiles for unrelated numbers.
- Import CSS to design the full canvas, including your own gutters. Use native React markup, @agentworks/dashboard controls or Recharts as appropriate; a card grid is not required. Choose your own palette, type and spacing. Align numbers, label units and keep series colours consistent. Pair colour with words or shapes.
- Distinguish first load, refresh, missing data, real zero, no matches and errors. Preserve filters on refresh and provide recovery. Confirm an action succeeded before showing a changed record.
- Inspect the saved dashboard at desktop and phone widths. Check long labels and chart resizing. Trace one value to its source and exercise a non-mutating filter through to detail and back. Never run a real write just to check appearance.

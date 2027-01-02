---
name: investviews
description: Answer real-estate market questions about a named place using the InvestViews CLI — median price, price per square metre, typical size, and how those moved period by period, for a country, region, province, city, district or neighbourhood, plus which markets are covered and how fresh each one is. Use when asked what property costs somewhere, how prices there have changed, whether a market is served, or to turn a place name into the id those figures are addressed by. Also use it whenever someone wants to compare places, find where to buy or invest with a budget, build a shortlist of options, or get a report to share — even when they do not name the data source or ask for a report. Requires the `investviews` binary and an API token.
---

# InvestViews

Market figures over real-estate listings, addressed by place.

The whole job has one shape:

> **find the place (free) → check whether asking is worth it (free) → spend ONE metered call → cite the period and the place**

Everything below exists so you do not skip a step and pay for a wrong answer.

## Setup

Install the CLI:

```sh
brew install Investviews/tap/investviews     # macOS
```

If the tap is not available, download the tarball for your platform from
<https://github.com/Investviews/investviews-cli/releases>, check it against `checksums.txt`, unpack
it, and put `investviews` on your `PATH`.

Then store a token once:

```sh
investviews auth login --token iv_live_xxxxxxxx
```

`INVESTVIEWS_TOKEN` in the environment works too and outranks the stored token. Check what is
configured with `investviews auth status` — it never prints a full token. If the user has no token,
say so and stop; nothing but `investviews version` works without one.

### When the MCP tools are present, use them

This plugin also starts `investviews mcp`, which serves the same calls as tools: `find_place`,
`browse_places`, `place_at_point`, `coverage`, `filters`, `usage` (free) and `market_stats`,
`price_history`, `compare_places` (metered). When you have those tools, call them instead of
shelling out to the CLI. Every rule below still applies — free before paid, one metered call per
question, cite the period and the place. A metered answer ends with the same `cost:` line; a free
one has none.

The server is the same `investviews` binary, so it must be installed first (`brew install`, above)
and it uses the token from `investviews auth login`. If the tools are missing, either the binary is
not on the `PATH`, or it is too old to have the `mcp` command (v0.2.1 and older do not —
`investviews version` says which one is installed, and `investviews mcp --help` answers
`unknown command` on an old one). Tell the user to upgrade the binary, and use the CLI commands below
meanwhile.

## 1. Free, then metered — read the `cost:` line

| command | cost |
|---|---|
| `geo browse`, `geo search`, `geo lookup`, `geo hexes` | **free**, uncounted |
| `coverage`, `usage` | **free**, uncounted |
| `stats current`, `stats history` | **METERED** |
| `report create` | **one use of the report limit** — see [The full market report](#the-full-market-report-of-one-area) |
| `report wait`, `report list`, `report get` | **free** |

Only the two `stats` commands spend quota, and only `report create` uses the report limit.
Everything else is free **by design** — the API charges
nothing for discovery so that a client looks a place up instead of guessing an id, because a guessed
id returns a confidently wrong answer.

What this means for you:

- **Never ask the user for permission to browse, search or check coverage.** Those cost nothing.
- **Do not burn metered calls exploring.** Resolve the place for free first, then spend once.
- Every run ends with a `cost:` line built from the quota headers the server actually sent. Read it.
  A free run says `cost: FREE — group metadata, uncounted · 1 request`; a metered one says
  `cost: METERED — group current · 1 request · 149 of 100000 used this cycle`. If you are unsure
  what a run cost, the answer is on that line, not in this document.
- `investviews usage` (free) shows what is left in each group.

## 2. Get a `geo_id` — never invent one

Only `geo search` takes a free-text name. Every other command takes an id that a previous call
returned. Two ways in:

```sh
investviews geo search russafa --country es      # a name you were given
investviews geo browse                           # nothing -> the 37 countries
investviews geo browse --parent es               # walk down from a country
```

Each result row prints the `geo_id` the next call takes, so you never type a name the API did not
give you.

### Names are not unique — the ancestor chain is how you choose

`geo search centro --country es` returns ten different places called "Centro" — in Madrid, Granada,
Málaga, Alicante, San Sebastián, Salamanca, Zaragoza and more. This is normal, not an error.

Every hit prints its chain:

```
2. Centro — macrozone, es
   geo_id: R9462466
   in:     Granada (city, R344685) › Granada (province, R349026) › Andalucía (region, R349044) › ES (country, es)
```

**Pick by the chain, never by the name.** If the user's question does not say which one, ask them —
show the chains and let them choose. Repeated names are common enough to assume ambiguity by
default: a 2026-08 measurement (before the current location tree, never re-measured) found **13.6 %**
of neighbourhood names repeated inside their own country. Quote that figure only with its date, or
not at all; the Madrid/Granada/Málaga example above is live and makes the point better.

### ⚠️ `--level` means two different things

Which one depends on `--parent`:

| call | what comes back |
|---|---|
| `geo browse --parent es --level city` | **every city in Spain** — a whole-level jump, from any region |
| `geo browse --parent R349055 --level city` | **only that region's** cities — a filter on its direct children |

The header line of the output says which of the two happened. Read it back rather than assuming.

### ⚠️ An empty result is usually the correct answer

Levels are **skipped, not shifted**. A city's direct children are macrozones, so
`geo browse --parent <city> --level microzone` returns nothing and **exits 0**. That is the honest
answer, not a failure.

When a `--level` filter comes back empty, **drop `--level`** and see what the place actually has
below it. Do not retry, and do not report the place as missing.

Depth is data-dependent. Reaching a neighbourhood in Spain took six calls
(countries → `es` → region → province → city → macrozone), but many branches correctly stop above
that, and `--parent es --level microzone` reaches one in two calls. **Do not promise the user a
number of steps.** The property that matters is that no name is ever guessed.

Two other notes on `geo browse`:

- At the root (no `--parent`) the API **ignores `--limit`** and returns all 37 countries. `--limit`
  works under a `--parent`. `--all` handles this: a page that comes back **longer** than the limit
  means the server ignored it, so there is no second page to ask for and the walk stops there.
- `--all` pages through everything; on `geo search` it is meaningless and the CLI says so.

## 3. Decide whether to spend — the three-state availability signal

Every geography row carries `prices_available` and `has_data` (servers older than 2026-09-20 send
`current_period`, a date, instead — the CLI reads either and prints the same lines). Together they
are **three** answers, not two:

| what the row says | what it means | what to do |
|---|---|---|
| `prices, data in the current period — ask stats current` | there are figures for the newest built period | spend one `stats current` |
| `prices, but nothing in the current period — try stats history, not a dead end` | **NOT "no data"** — too little in the CURRENT period only | try `stats history` |
| `no prices — dead end, do not spend a metered call` | nothing is held for this place | stop; pick another place |

On an older server the first line names the period instead:
`prices, current period 2026-08-01 — ask stats current`. It means the same thing.

**The middle state is the one that gets misread.** "Nothing in the current period" is not an empty
market. Live example: Montenegro (`me`) had nothing in the current period, `stats current --geo-id me`
returned zero rows — and `stats history --geo-id me` returned real figures, $3,271/m² median for
2025-09. Treating that place as dead would have thrown away the answer.

⚠️ **The signal is necessary, never sufficient.** It is measured over the whole place, across every
`ad_type`, before your filters apply. "Data in the current period" with a narrow `--rooms` or price
band can still come back with zero rows — and the API calls "nothing this period" *conservative*,
not proof. Treat the first line as "worth asking" and the middle one as "probably not".

`stats current` on a covered place holding nothing is a **normal answer with zero rows, exit 0** —
not an error, and not a price of zero. Never report it as "the price is 0".

**An empty answer says why.** The CLI prints a `Why:` line with the API's own reason, and — when
the API names them — the periods that DO hold data for your segment. Act on the reason:

| `Why:` reason | what to do |
|---|---|
| `no_data_for_selection` | your filters matched nothing — widen them |
| `below_minimum_sample` | too few listings to publish a figure — try `stats history`, or a wider area |
| `period_not_built` | the newest period is not built yet — ask again after the next build, or use `stats history` |
| `no_data_for_place` | we hold nothing here for this segment — pick another place or segment |
| `not_determined` | the API could not tell — treat it like `below_minimum_sample` |

If the `Why:` block names a range (`This segment has data from … to …`), ask `stats history` inside
that range: that call can succeed. The reason describes **our aggregate**, never the market — never
tell a user "nothing was for sale".

## 4. Spend one metered call, then cite it

```sh
investviews stats current --geo-id R14727511
investviews stats history --geo-id R14727511 --from 2025-01
```

Useful filters, all optional: `--ad-type` (defaults to `real_estate_residential`), `--ad-sub-type`
(`buy` or `rent`, defaults to `buy`), `--rooms`, `--min-size` / `--max-size`,
`--min-price-usd` / `--max-price-usd`, `--currency`.

⚠️ **Price filters are always USD**, whatever `--currency` displays. `--currency` only converts the
figures on the way out; it never changes which listings are selected.

A territory is named by **exactly one** of `--geo-id`, `--h3`, or `--lat`/`--lng`/`--radius-km`.
Two selectors are refused locally, before any request, so the mistake costs nothing.

⚠️ **`--res` belongs to the circle alone.** It is refused locally alongside `--geo-id` (a place is
answered as one row from its own boundary, so there is no cell size to choose) and alongside `--h3`
(a cell states its own resolution). If an empty answer makes you want a coarser view of a
**place**, the move is a wider filter set or `stats history`, never `--res`.

### ⚠️ Asking about cells: pipe with `--ids-only`

```sh
investviews geo hexes R344953 --all --ids-only | investviews stats current --h3 -
```

The plain `geo hexes` output is written for a reader — a header line, an availability sentence and
a cost line around the ids — so piping it **without** `--ids-only` sends those words to the metered
endpoint as cell ids. `--ids-only` prints the ids and nothing else. Every `--h3` value is checked
against the H3 bit layout before anything is sent — mode, resolution, base cell and all 15 digit
slots — so a word from a rendered listing fails locally and free instead of spending a request. (The
one id that still gets sent is a well-formed one naming a pentagon path that does not exist; the
server answers `400`. Ruling that out locally needs the pentagon table, which the CLI does not
carry.) Use `--all` as well, or the answer describes only the first page of the place.

### Citing the answer

Always say **which place** and **which window**. The figures describe one complete period, not
today:

> Russafa (a neighbourhood of València, Spain): median **$5,187/m²**, median price **$486,162**,
> median size **95 m²** — for the period **2026-08-01** (rolling 3 months,
> **2026-06-01 → 2026-08-31**), as of **2026-08-31**, in USD.

Three rules that keep a citation honest:

- **Never call it a live or current price.** The newest answer is the newest *complete* period and
  can be more than a month old.
- **A row marked `estimated` is pooled from neighbouring cells (~1.2 km)**, not that cell's own
  market. Say so.
- **Never add figures across periods.** Each period is an independent aggregate, and at
  `rolling_3m` two neighbouring windows overlap by two months. Compare periods; never sum them.

## 5. Comparisons, shortlists and reports

Many people who ask are not analysts: "my friend has $50k, where should he invest?", "is Lviv or
Kraków better for a rental flat?". They cannot tell you which command to run, which figure
matters, or what shape of answer they want. They will not ask for a report, because they do not
know one is possible. Your job is to turn the question into a structured answer they can use and
pass on.

### Ask once, with defaults, before spending

When the request is broad, ask **one short round** of questions before any metered call. Offer
choices and a default for each, so "go" is a complete answer. Skip anything the request already
says, and never ask for something you can find for free (ids, coverage).

| ask about | why it matters | default |
|---|---|---|
| budget and currency | sets `--max-price-usd` and what "affordable" means | as stated |
| the goal — rental income, price growth, or a home to live in | decides the figures: rent and yield, `stats history`, or size and rooms | income + growth, for an investment question |
| property type — flat (rooms), house, commercial, land… | check first what the data holds for that country, and say what is missing | flats |
| where — regions or cities to include or exclude | a shortlist without limits costs many metered calls | the largest cities |
| what they want back — a short answer in chat, a comparison table, or a report to send on (a web page or a PDF) | this is the question a non-technical person cannot phrase | a table, then offer a report |
| who reads it, and in which language | a report for a friend may need another language | the user's language |

A specific question is not a broad one. "What do 1-room flats cost in Lviv, Ternopil and
Ivano-Frankivsk?" needs no questions and no extras: answer it with the core columns below, one
metered call per place. Fetch rent, yield and history only when the goal is investment — otherwise
offer them in one line ("I can add rent and the 12-month trend — 6 more calls"). "Use defaults"
means the defaults of the question asked, not the investment set.

Before a sweep of many places, say roughly how many metered calls it will take and what is left
(`investviews usage` is free). "About 60 calls of your 100,000" is enough.

### Offer the report — do not wait to be asked

When the answer compares several places or options, end by offering a report, and say what it
would contain: the comparison table, the short answer, the trend, what is missing and why. Build
it from the `stats` calls you already made.

That report is yours to assemble. It is not the market report of the next section, and it needs no
use of the report limit.

### The full market report of one area

InvestViews also makes its own market report: one area, homes, the last complete quarter, in EUR and
in English. It costs more than statistics: **one report is one use of the report limit of the
account**, which the website shares.

⚠️ **A question about a price, a trend or a comparison goes to `stats`, not to a report.** Use
`report create` only when the user asks for the full InvestViews market report of one area.

1. Run `investviews report list` first. To read a report that the account has is free:
   `investviews report get <id>`. A row can name a place by its `geo_id`.
2. Say that a new report is one use of the report limit, and **get a yes before the call**.
3. Run `investviews report create --geo-id <id> --wait`. The selectors are those of `stats current`.
4. `investviews report get <id> --json > report.json` saves the complete report.

- Never call `report create` in a loop, and never for a list of places.
- The same request again is free until `valid_till`, or until a new quarter starts.
- A failed report costs nothing. Say why it failed, and ask before you try again.
- `unknown command "report"` means an old binary: tell the user to upgrade it.
- On `reports_not_in_plan`, `report_limit_reached` or `read_only_token`: say it, do not retry, and
  answer with `stats` instead. No plan on sale today includes reports by API.

### The comparison table

Every comparison of places carries the core columns. Add the investment columns only when the goal
is investment.

| column | when | why |
|---|---|---|
| **median asking price per m²** | always | the one figure you can compare across cities and flat sizes — never leave it out |
| median asking price | always | what the typical listing costs |
| median size (m²) | always | what that price buys |
| median asking rent / month (and per m²) | investment | for an income goal |
| gross yield | investment | derived — see below |
| price change over 12 months | investment | from `stats history`, per m² |

Figures are easy to misread. People take "Ivano-Frankivsk 1-room $50,100" as the price of a real
flat. Prevent that:

- **Name the statistic in every header.** "Median asking price", not "Price". "Median size", not
  "Size". "Median" alone is not enough in a sentence either — say "median asking price of 1-room
  flats listed in August 2026".
- **Put one plain sentence above the table:** every figure is the median of the asking prices of
  listings in that place, for that period. It is not the price of one flat and not a sale price.
  The API never returns single listings.
- **Mark what you computed, apart from what the API returned.** Gross yield = 12 × median rent ÷
  median price. An estimate built from two medians (rent per m² × a size) is an estimate: prefix
  it with `~` and say in a footnote how you computed it. Your own judgements (a risk rating, a
  ranking) are labelled as yours.
- **"What the budget buys"** comes from a price filter: the median size of listings priced inside
  the budget (`--min-price-usd`/`--max-price-usd`). Say it that way — "listings between $38k and
  $52k have a median size of 32 m²" — not "the budget buys 32 m²".
- **Cite once, at the top:** period, window, currency, "as of", and that these are asking prices
  from listings.
- **Say what is missing and why** — a property type the data does not hold for that country, a
  city with no figures for that room count.

## Exit codes — recover, do not guess

| code | meaning | what to do |
|---|---|---|
| 0 | success, **including an empty result** | use the answer as it is |
| 1 | any other failure, including a mistake caught before the request was sent | read the message; fix and retry |
| 2 | money — quota or report limit spent, or the subscription is not active | stop. Tell the user. `investviews usage` is free and shows what is left, and the refill date on a renewing plan. A Free trial never refills. For `report_limit_reached` the error itself gives the count and the reset date (`usage` does not show them): answer with `stats` |
| 3 | credentials — no token, bad token, or read-only on a write | tell the user to run `auth login`; do not retry |
| 4 | **`not_covered`** — nothing is held for that country at all | retrying NEVER works. Pick another market; `investviews coverage` lists them |

### ⚠️ Do not conflate `not_covered` with `unknown_place`

They look alike and mean opposite things:

| | `not_covered` (exit 4) | `unknown_place` (exit 1) |
|---|---|---|
| what happened | the whole country is outside the data | nothing matched **inside** a market that IS served |
| example | `geo search springfield --country us` | `geo search springfield --country jp` |
| next move | pick another country | re-search with a different spelling, or browse down to it |

Verified live 2026-09-12. Retrying an exit 4 is guaranteed to fail again; retrying an exit 1 with a
better name often works.

A `429` is **never** a quota problem — it is a burst limit. Wait and retry.

## Command reference

| command | cost | what it does |
|---|---|---|
| `geo browse [--parent ID] [--level L] [--limit N] [--page N] [--all]` | free | walk the geography from the countries down |
| `geo search <name> [--country cc] [--level L] [--limit N]` | free | resolve a name to a `geo_id` |
| `geo lookup --h3 ID` or `--lat --lng [--res N]` | free | name the zones containing one cell or point |
| `geo hexes <geo_id> [--all] [--ids-only]` | free | list a place's H3 cells; `--ids-only` prints ids alone, for a pipe |
| `coverage [--country cc]` | free | which markets are served, and how fresh each is |
| `usage` | free | what this token has spent and has left |
| **`stats current --geo-id ID`** | **METERED** | figures for the newest built period |
| **`stats history --geo-id ID [--from YYYY-MM] [--to YYYY-MM]`** | **METERED** | the same figures, period by period |
| **`report create --geo-id ID [--wait]`** | **report limit** | ask for the full market report of one area |
| `report wait <id>` | free | wait until a report is ready |
| `report list` | free | the reports of the account, newest first |
| `report get <id>` | free | show one report; `--json` prints all of it |

`--json` on any command prints JSON on stdout and moves the `cost:` line to stderr, so stdout pipes
into `jq`. Prefer it when you need to read a field rather than show a table.

## Worked example — "what do flats cost in Russafa, Valencia?"

```
$ investviews geo search russafa --country es
1 hit(s) for "russafa".
Same-named places are told apart by the chain under each hit, never by the name.

1. Russafa — microzone, es
   geo_id: R14727511
   in:     l'Eixample (macrozone, R4231821) › València (city, R344953) › València / Valencia (province, R349000) › Comunitat Valenciana (region, R349043) › ES (country, es)
   prices, data in the current period — ask stats current

cost: FREE — group metadata, uncounted · 1 request
```

One hit, the chain confirms it is the Valencia one, and the availability line says the newest
period holds figures. Now spend the one metered call:

```
$ investviews stats current --geo-id R14727511
Russafa (microzone, es) — geo_id R14727511 · selector geo_id · grain geo
period 2026-08-01 (rolling_3m) · window 2026-06-01 → 2026-08-31 · as_of 2026-08-31 · fx 2026-07-15 · figures in USD
filters: real_estate_residential / buy · price filters are USD whatever the display currency is

1 row(s).

ID  NAME     LEVEL  MEDIAN USD/m²  MEDIAN PRICE  MEDIAN m²  P05/m²  P95/m²  NOTES
—   Russafa  —      5187           486162        95         2749    8100    —

cost: METERED — group current · 1 request · 149 of 100000 used this cycle
```

Two calls, one of them paid, and the citation is in the header line: period `2026-08-01`, window
`2026-06-01 → 2026-08-31`, as of `2026-08-31`, USD.

## Installing this plugin

```
/plugin marketplace add Investviews/investviews-cli
/plugin install investviews@investviews-cli
```

## More

- Endpoint-level notes and the quota groups: `docs/api.md` in this repository.
- The contract itself is served live and is the only copy that cannot drift:
  <https://api.investviews.ai/public/v1/openapi.yaml>
- Error reference: <https://docs.investviews.ai/errors.html>

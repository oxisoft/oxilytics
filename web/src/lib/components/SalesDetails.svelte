<script>
  // Sales details (OL-39): the full money view, used by the portfolio Sales
  // page and the product Sales tab. Own period switch (last 12 months, all
  // time, or the filter bar's period), because sales are sparse and the
  // filter's 30-day default is usually empty. Honours the filter's platform.
  import { link } from 'svelte-spa-router';
  import { api, qs } from '../api.js';
  import { filter } from '../filter.svelte.js';
  import { session } from '../session.svelte.js';
  import { STORE_PLATFORMS } from '../format.js';
  import { fmtMoney, fmtNum, fmtMonth, fmtDate, countryName, productIcon, PLATFORM_LABEL, PLATFORM_COLOR, SALE_KIND_LABEL } from '../format.js';
  import KpiCard from './KpiCard.svelte';
  import ChartView from './ChartView.svelte';
  import PlatformGlyph from './PlatformGlyph.svelte';
  import Icon from './Icon.svelte';
  import Skeleton from './Skeleton.svelte';

  // showPlatform: own platform switch (the Sales page has no filter bar).
  // allowRange: offer the filter bar's period (product page, where it shows).
  let { productId = null, products = [], showPlatform = false, allowRange = false } = $props();

  let mode = $state('12m'); // 12m | all | range
  let ov = $state(null);
  let data = $state(null);
  let error = $state('');
  let loading = $state(false);

  function iso(d) { return d.toISOString().slice(0, 10); }
  function yesterday() { const d = new Date(); d.setUTCDate(d.getUTCDate() - 1); return d; }

  const range = $derived.by(() => {
    if (mode === 'range') return { from: filter.from, to: filter.to };
    const to = yesterday();
    if (mode === '90d') { const f = new Date(to); f.setUTCDate(f.getUTCDate() - 89); return { from: iso(f), to: iso(to) }; }
    if (mode === 'all') {
      const f = ov?.first_day ? ov.first_day.slice(0, 7) + '-01' : iso(to);
      return { from: f, to: iso(to) };
    }
    const f = new Date(Date.UTC(to.getUTCFullYear(), to.getUTCMonth() - 11, 1));
    return { from: iso(f), to: iso(to) };
  });
  // Strings, so the load effect does not re-run for an equal range object.
  const rangeFrom = $derived(range.from);
  const rangeTo = $derived(range.to);
  const bucket = $derived.by(() => {
    const days = (Date.parse(rangeTo) - Date.parse(rangeFrom)) / 86400000 + 1;
    return days <= 62 ? 'day' : days <= 190 ? 'week' : 'month';
  });

  async function load() {
    loading = true; error = '';
    const scope = { product_id: productId || undefined, platform: filter.platform || undefined };
    try {
      ov = await api.get('/revenue/overview' + qs(scope));
      const p = { ...scope, ...range };
      const [summary, series, byProduct, bySku, byCountry, rows] = await Promise.all([
        api.get('/revenue/summary' + qs(p)),
        api.get('/revenue/series' + qs({ ...p, group: 'platform', bucket })),
        productId ? Promise.resolve(null) : api.get('/revenue/breakdown' + qs({ ...p, group: 'product' })),
        api.get('/revenue/breakdown' + qs({ ...p, group: 'sku' })),
        api.get('/revenue/breakdown' + qs({ ...p, group: 'country' })),
        api.get('/revenue/rows' + qs({ ...p, limit: 200 })),
      ]);
      data = { summary, series, byProduct, bySku, byCountry, rows };
    } catch (e) { error = e.message || 'Could not load sales'; }
    finally { loading = false; }
  }
  $effect(() => { productId; filter.platform; rangeFrom; rangeTo; bucket; if (session.canViewRevenue) load(); });

  const cur = $derived(data?.summary?.currency || ov?.currency || 'EUR');
  const money = (v, compact = false) => fmtMoney(v, cur, compact);
  const t = $derived(data?.summary?.totals);
  const avg = $derived(t && t.sales > 0 ? t.proceeds / t.sales : null);
  const prevAvg = $derived(data?.summary?.prev?.sales > 0 ? data.summary.prev.proceeds / data.summary.prev.sales : null);
  const hasSeries = $derived(!!data?.series?.series?.some((s) => s.values.some((v) => v)));

  // SKU -> kind and app, from the sales list, so an item row can say what it is.
  const skuInfo = $derived.by(() => {
    const m = {};
    for (const r of data?.rows?.rows || []) if (r.kind !== 'refund') m[r.sku] ??= { kind: r.kind, app: r.app, platform: r.platform };
    return m;
  });
  const productById = $derived(Object.fromEntries((products || []).map((p) => [String(p.product?.id ?? p.id), p])));

  const modeOptions = $derived([
    ['90d', 'Last 90 days'],
    ['12m', 'Last 12 months'],
    ['all', 'All time'],
    ...(allowRange ? [['range', 'Selected period']] : []),
  ]);
  const platforms = $derived.by(() => {
    const out = [];
    for (const [st, v] of Object.entries(session.setup?.stores || {})) if (v.configured) out.push(...(STORE_PLATFORMS[st] || []));
    return out.length ? [...new Set(out)] : ['ios', 'macos', 'android'];
  });
  function shown(rows) { return (rows || []).filter((r) => r.proceeds > 0 || r.sales > 0); }
</script>

{#snippet ranked(title, rows, labelFor, iconFor = null)}
  {@const list = shown(rows)}
  {@const max = list.length ? Math.max(...list.map((r) => r.proceeds)) : 0}
  {@const total = list.reduce((a, r) => a + Math.max(r.proceeds, 0), 0)}
  <div class="card flex min-w-0 flex-col">
    <h3 class="mb-3 text-sm font-medium">{title}</h3>
    {#if list.length}
      <ul class="space-y-2.5">
        {#each list.slice(0, 8) as r (r.key)}
          <li class="min-w-0">
            <div class="flex items-center gap-2 text-sm">
              {@render iconFor?.(r)}
              <span class="min-w-0 flex-1 truncate" title={labelFor(r)}>{labelFor(r)}</span>
              <span class="shrink-0 font-semibold tabular-nums">{money(r.proceeds)}</span>
            </div>
            <div class="mt-1 flex items-center gap-2">
              <div class="h-1.5 flex-1 overflow-hidden rounded-full bg-zinc-100 dark:bg-zinc-800"><div class="h-full rounded-full bg-emerald-500" style="width:{max > 0 ? Math.max((r.proceeds / max) * 100, 2) : 0}%"></div></div>
              <span class="w-20 shrink-0 text-right text-[11px] text-zinc-400 tabular-nums">{fmtNum(r.sales)} {r.sales === 1 ? 'sale' : 'sales'} · {total ? ((Math.max(r.proceeds, 0) / total) * 100).toFixed(0) : 0}%</span>
            </div>
          </li>
        {/each}
      </ul>
      {#if list.length > 8}<p class="mt-3 text-xs text-zinc-400">and {list.length - 8} more, in the sales list below</p>{/if}
    {:else}
      <p class="py-8 text-center text-sm text-zinc-400">No sales in this period</p>
    {/if}
  </div>
{/snippet}

{#if !session.canViewRevenue}
  <p class="card text-sm text-zinc-500">Your account cannot see revenue. An admin can switch it on in Settings, Users.</p>
{:else}
  <div class="mb-4 flex flex-wrap items-center gap-2">
    <div class="inline-flex flex-wrap rounded-lg bg-zinc-100 p-0.5 text-sm dark:bg-zinc-800" role="group" aria-label="Sales period">
      {#each modeOptions as [k, label] (k)}
        <button class="rounded-md px-3 py-1 {mode === k ? 'bg-white font-medium shadow-sm dark:bg-zinc-900' : 'text-zinc-500 hover:text-zinc-800 dark:hover:text-zinc-200'}" aria-pressed={mode === k} onclick={() => (mode = k)}>{label}</button>
      {/each}
    </div>
    {#if showPlatform}
      <div class="inline-flex rounded-lg bg-zinc-100 p-0.5 text-sm dark:bg-zinc-800" role="group" aria-label="Platform">
        {#each ['', ...platforms] as pl (pl)}
          <button class="inline-flex items-center gap-1.5 rounded-md px-3 py-1 {filter.platform === pl ? 'bg-white font-medium shadow-sm dark:bg-zinc-900' : 'text-zinc-500 hover:text-zinc-800 dark:hover:text-zinc-200'}" aria-pressed={filter.platform === pl} title={pl ? PLATFORM_LABEL[pl] : 'All platforms'} onclick={() => filter.setPlatform(pl)}>{#if pl}<PlatformGlyph platform={pl} class="h-3.5 w-3.5" /><span class="hidden sm:inline">{PLATFORM_LABEL[pl]}</span>{:else}All{/if}</button>
        {/each}
      </div>
    {:else if filter.platform}<span class="badge gap-1 bg-zinc-100 dark:bg-zinc-800"><PlatformGlyph platform={filter.platform} class="h-3 w-3" />{PLATFORM_LABEL[filter.platform]} only</span>{/if}
    <div class="ml-auto flex items-center gap-2">
      {#if !productId}<a href="/payouts" use:link class="btn-secondary">Payouts</a>{/if}
      <a class="btn-secondary" href={'/api/revenue/export.csv' + qs({ product_id: productId || undefined, platform: filter.platform || undefined, ...range })} download><Icon name="download" />CSV</a>
    </div>
  </div>

  {#if error}
    <div class="card text-sm text-red-600">{error} <button class="underline" onclick={load}>Try again</button></div>
  {:else if !data}
    <Skeleton rows={8} />
  {:else if ov && !ov.has_sales}
    <div class="card py-12 text-center">
      <span class="mx-auto grid h-12 w-12 place-items-center rounded-2xl bg-emerald-50 text-emerald-600 dark:bg-emerald-500/10 dark:text-emerald-400"><Icon name="sales" class="h-6 w-6" /></span>
      <h2 class="mt-3 font-medium">No sales yet</h2>
      <p class="mx-auto mt-1 max-w-md text-sm text-zinc-500">Paid downloads, in-app purchases, subscriptions and refunds appear here once a store reports them. The daily sync reads the App Store sales reports and the Google Play sales files.</p>
    </div>
  {:else}
    <div class="space-y-4 {loading ? 'opacity-60' : ''}">
      <div class="grid grid-cols-2 gap-3 md:grid-cols-4">
        <KpiCard label="Proceeds" value={t.proceeds} prev={mode === 'all' ? null : data.summary.prev.proceeds} format={money} split={Object.fromEntries(Object.entries(data.summary.by_platform || {}).map(([k, v]) => [k, v.proceeds]))} sub="after store commission" />
        <KpiCard label="Sales" value={t.sales} prev={mode === 'all' ? null : data.summary.prev.sales} format={fmtNum} sub="units sold" />
        <KpiCard label="Refunds" value={t.refunds} prev={mode === 'all' ? null : data.summary.prev.refunds} format={fmtNum} invert sub={t.sales ? ((t.refunds / t.sales) * 100).toFixed(0) + '% of sales' : 'units refunded'} />
        <KpiCard label="Average per sale" value={avg} prev={mode === 'all' ? null : prevAvg} format={(v) => (v === null ? '—' : money(v))} sub="proceeds ÷ sales" />
      </div>
      {#if t.missing}<p class="text-xs text-amber-600">{t.missing} sales rows have no exchange rate yet and are not in the totals.</p>{/if}

      <div class="card">
        <div class="mb-2 flex flex-wrap items-baseline justify-between gap-2">
          <h3 class="text-sm font-medium">Proceeds over time</h3>
          <span class="text-xs text-zinc-400">per {bucket} · {fmtDate(range.from)} to {fmtDate(range.to)}</span>
        </div>
        {#if hasSeries}
          <ChartView type="bar" stacked labels={data.series.buckets} series={data.series.series.map((s) => ({ key: s.key, label: PLATFORM_LABEL[s.key] || s.label, values: s.values }))} height={240} yFormat={(v) => money(v, true)} xUnit={bucket === 'month' ? 'mon' : bucket} />
        {:else}
          <div class="grid h-[240px] place-items-center rounded-lg border border-dashed border-zinc-200 text-sm text-zinc-400 dark:border-zinc-800">No sales in this period{#if mode !== 'all'} · <button class="ml-1 underline" onclick={() => (mode = 'all')}>show all time</button>{/if}</div>
        {/if}
      </div>

      <div class="grid gap-4 {productId ? 'md:grid-cols-2' : 'lg:grid-cols-3'}">
        {#if !productId}
          {@render ranked('By product', data.byProduct?.rows, (r) => r.label, productIconSnippet)}
        {/if}
        {@render ranked('By item', data.bySku?.rows, (r) => (SALE_KIND_LABEL[skuInfo[r.key]?.kind] ? `${r.label} · ${SALE_KIND_LABEL[skuInfo[r.key].kind]}` : r.label), skuIconSnippet)}
        {@render ranked('By country', data.byCountry?.rows, (r) => countryName(r.key), countrySnippet)}
      </div>

      <div class="card overflow-hidden p-0">
        <div class="flex flex-wrap items-baseline justify-between gap-2 px-4 py-3">
          <h3 class="text-sm font-medium">Sales list</h3>
          <span class="text-xs text-zinc-400">{data.rows.total > data.rows.rows.length ? `latest ${data.rows.rows.length} of ${fmtNum(data.rows.total)} rows · CSV has all` : `${fmtNum(data.rows.total)} ${data.rows.total === 1 ? 'row' : 'rows'}`} · one row per day, item, country</span>
        </div>
        <ul class="divide-y divide-zinc-100 border-t border-zinc-100 sm:hidden dark:divide-zinc-800 dark:border-zinc-800">
          {#each data.rows.rows as r, i (i)}
            <li class="flex items-center gap-3 px-4 py-2.5">
              <PlatformGlyph platform={r.platform} class="h-4 w-4 shrink-0 text-zinc-400" />
              <div class="min-w-0 flex-1">
                <div class="truncate text-sm font-medium">{productId ? (SALE_KIND_LABEL[r.kind] || r.kind) : (r.product || r.app)}</div>
                <div class="truncate text-xs text-zinc-500">{fmtDate(r.day)} · {countryName(r.country)}{#if !productId} · {SALE_KIND_LABEL[r.kind] || r.kind}{/if}{#if r.units > 1} · {r.units}×{/if}</div>
              </div>
              <div class="shrink-0 text-right">
                <div class="text-sm font-semibold tabular-nums {r.kind === 'refund' ? 'text-red-600 dark:text-red-400' : ''}">{r.proceeds_rc === null ? '—' : money(r.proceeds_rc)}</div>
                {#if r.currency !== cur}<div class="text-[11px] text-zinc-400 tabular-nums">{fmtMoney(r.proceeds, r.currency)}</div>{/if}
              </div>
            </li>
          {:else}
            <li class="py-8 text-center text-sm text-zinc-400">No sales in this period</li>
          {/each}
        </ul>
        <div class="hidden overflow-x-auto sm:block">
          <table class="table">
            <thead><tr><th>Date</th>{#if !productId}<th>Product</th>{/if}<th>Item</th><th>Country</th><th class="text-right">Units</th><th class="text-right">Proceeds</th><th class="text-right">In {cur}</th></tr></thead>
            <tbody>
              {#each data.rows.rows as r, i (i)}
                <tr class={r.kind === 'refund' ? 'text-red-600 dark:text-red-400' : ''}>
                  <td class="whitespace-nowrap text-xs">{fmtDate(r.day)}</td>
                  {#if !productId}
                    <td class="max-w-[14rem]">
                      {#if r.product_id}<a href="/products/{r.product_id}" use:link class="flex items-center gap-1.5 hover:underline"><PlatformGlyph platform={r.platform} class="h-3.5 w-3.5 text-zinc-400" /><span class="truncate">{r.product || r.app}</span></a>
                      {:else}<span class="flex items-center gap-1.5"><PlatformGlyph platform={r.platform} class="h-3.5 w-3.5 text-zinc-400" /><span class="truncate">{r.app}</span></span>{/if}
                    </td>
                  {/if}
                  <td class="whitespace-nowrap">
                    <span class="font-mono text-xs">{r.sku}</span>
                    <span class="badge ml-1 {r.kind === 'refund' ? 'bg-red-50 text-red-700 dark:bg-red-500/10 dark:text-red-400' : 'bg-zinc-100 text-zinc-600 dark:bg-zinc-800 dark:text-zinc-300'}">{SALE_KIND_LABEL[r.kind] || r.kind}</span>
                  </td>
                  <td class="whitespace-nowrap">{countryName(r.country)}</td>
                  <td class="text-right tabular-nums">{r.units}</td>
                  <td class="whitespace-nowrap text-right text-zinc-500 tabular-nums">{fmtMoney(r.proceeds, r.currency)}</td>
                  <td class="whitespace-nowrap text-right font-semibold tabular-nums">{r.proceeds_rc === null ? '—' : money(r.proceeds_rc)}</td>
                </tr>
              {:else}
                <tr><td colspan="7" class="py-8 text-center text-zinc-400">No sales in this period</td></tr>
              {/each}
            </tbody>
          </table>
        </div>
      </div>
    </div>
  {/if}
{/if}

{#snippet productIconSnippet(r)}
  {@const p = productById[r.key]}
  {#if p && productIcon(p)}<img src={productIcon(p)} alt="" class="h-5 w-5 shrink-0 rounded" />
  {:else}<span class="grid h-5 w-5 shrink-0 place-items-center rounded bg-zinc-100 text-[10px] font-semibold text-zinc-500 dark:bg-zinc-800">{(r.label || '?')[0]}</span>{/if}
{/snippet}
{#snippet skuIconSnippet(r)}
  {#if skuInfo[r.key]}<PlatformGlyph platform={skuInfo[r.key].platform} class="h-3.5 w-3.5 shrink-0 text-zinc-400" />{/if}
{/snippet}
{#snippet countrySnippet(r)}
  <span class="w-6 shrink-0 font-mono text-[11px] text-zinc-400">{r.key}</span>
{/snippet}

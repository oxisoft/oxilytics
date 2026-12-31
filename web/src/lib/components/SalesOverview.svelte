<script>
  // Sales overview card (OL-39), shared by the dashboard and the product
  // Overview tab. It shows the money picture that always has an answer
  // (last 12 calendar months, lifetime, last sale, best month) instead of the
  // filter's date range: sales of a small portfolio are sparse, and a 30-day
  // block was empty most days, which read as "nothing imported".
  import { link } from 'svelte-spa-router';
  import { api, qs } from '../api.js';
  import { session } from '../session.svelte.js';
  import { fmtMoney, fmtNum, fmtPct, fmtAgo, fmtMonth, fmtDate, countryName, PLATFORM_LABEL, PLATFORM_COLOR, SALE_KIND_LABEL } from '../format.js';
  import ChartView from './ChartView.svelte';
  import PlatformGlyph from './PlatformGlyph.svelte';
  import Icon from './Icon.svelte';
  import Skeleton from './Skeleton.svelte';

  // productId: scope to one product (product page); platform: the filter's
  // platform. Details go to detailsHref (a route) or call onDetails (a tab).
  // period: optional /revenue/summary of the filter range, shown as one tile
  // so the selected period is still answered.
  let { productId = null, platform = '', detailsHref = '', onDetails = null, period = null, periodLabel = 'Selected period' } = $props();

  let ov = $state(null);
  let failed = $state(false);

  async function load() {
    failed = false;
    try {
      ov = await api.get('/revenue/overview' + qs({ product_id: productId || undefined, platform: platform || undefined }));
    } catch { ov = null; failed = true; }
  }
  $effect(() => { productId; platform; if (session.canViewRevenue) load(); });

  const cur = $derived(ov?.currency || 'EUR');
  const money = (v, compact = false) => fmtMoney(v, cur, compact);
  const delta = $derived(ov && ov.prev_year.proceeds > 0 ? ((ov.year.proceeds - ov.prev_year.proceeds) / ov.prev_year.proceeds) * 100 : null);
  const avg = $derived(ov && ov.year.sales > 0 ? ov.year.proceeds / ov.year.sales : null);
  const split = $derived.by(() => {
    const rows = Object.entries(ov?.by_platform || {}).map(([k, v]) => ({ key: k, value: v.proceeds })).filter((r) => r.value > 0).sort((a, b) => b.value - a.value);
    const tot = rows.reduce((a, r) => a + r.value, 0);
    return rows.map((r) => ({ ...r, share: tot ? (r.value / tot) * 100 : 0 }));
  });
  const hasYear = $derived(!!ov && ov.series.some((s) => s.values.some((v) => v)));
  const periodDelta = $derived(period && period.prev?.proceeds > 0 ? ((period.totals.proceeds - period.prev.proceeds) / period.prev.proceeds) * 100 : null);
</script>

{#if session.canViewRevenue}
  {#if !ov && !failed}
    <div class="card"><Skeleton rows={4} /></div>
  {:else if failed}
    <div class="card text-sm text-zinc-500">Sales could not be loaded. <button class="underline" onclick={load}>Try again</button></div>
  {:else if !ov.has_sales}
    <div class="card flex items-center gap-4">
      <span class="grid h-10 w-10 shrink-0 place-items-center rounded-xl bg-emerald-50 text-emerald-600 dark:bg-emerald-500/10 dark:text-emerald-400"><Icon name="sales" class="h-5 w-5" /></span>
      <div class="min-w-0 flex-1">
        <h2 class="font-medium">Sales</h2>
        {#if productId}
          <p class="text-sm text-zinc-500">No sales for this product{platform ? ' on ' + (PLATFORM_LABEL[platform] || platform) : ''} yet. Paid downloads, in-app purchases and subscriptions show up here after the daily sync.</p>
        {:else}
          <p class="text-sm text-zinc-500">No sales imported yet. They come from the stores' sales reports during the daily sync{#if session.isAdmin}; the App Store needs its vendor number in <a href="/settings/stores" use:link class="underline">store settings</a>{/if}.</p>
        {/if}
      </div>
    </div>
  {:else}
    <section class="card overflow-hidden p-0" aria-labelledby="sales-ov-h">
      <header class="flex flex-wrap items-center gap-3 border-b border-zinc-100 px-5 py-3 dark:border-zinc-800">
        <span class="grid h-9 w-9 place-items-center rounded-xl bg-emerald-50 text-emerald-600 dark:bg-emerald-500/10 dark:text-emerald-400"><Icon name="sales" class="h-[18px] w-[18px]" /></span>
        <div class="min-w-0 flex-1">
          <h2 id="sales-ov-h" class="font-semibold leading-tight">Sales</h2>
          <p class="text-xs text-zinc-500">Last 12 months · {fmtMonth(ov.year_from)} to {fmtMonth(ov.year_to)}</p>
        </div>
        {#if onDetails}
          <button class="btn-secondary" onclick={onDetails}>Sales details<Icon name="chevron" class="h-3.5 w-3.5" /></button>
        {:else if detailsHref}
          <a href={detailsHref} use:link class="btn-secondary">Sales details<Icon name="chevron" class="h-3.5 w-3.5" /></a>
        {/if}
      </header>

      <div class="grid lg:grid-cols-5">
        <div class="flex flex-col gap-4 border-zinc-100 p-5 lg:col-span-2 lg:border-r dark:border-zinc-800">
          <div>
            <div class="text-xs font-medium text-zinc-500"><span class="uppercase tracking-wide">Proceeds</span> · after store commission, in {cur}</div>
            <div class="mt-1 flex flex-wrap items-baseline gap-2">
              <span class="text-4xl font-semibold tracking-tight tabular-nums">{money(ov.year.proceeds)}</span>
              {#if delta !== null}
                <span class="rounded-full px-2 py-0.5 text-xs font-semibold {delta >= 0 ? 'bg-emerald-50 text-emerald-700 dark:bg-emerald-500/10 dark:text-emerald-400' : 'bg-red-50 text-red-700 dark:bg-red-500/10 dark:text-red-400'}">{fmtPct(delta, 0)}</span>
              {:else if ov.year.proceeds > 0}
                <span class="rounded-full bg-emerald-50 px-2 py-0.5 text-xs font-semibold text-emerald-700 dark:bg-emerald-500/10 dark:text-emerald-400">New</span>
              {/if}
            </div>
            <div class="text-xs text-zinc-400">{delta !== null ? 'vs the 12 months before' : ov.year.proceeds > 0 ? 'first sales in this window' : 'no sales in the last 12 months'}</div>
          </div>

          {#if split.length}
            <div>
              <div class="flex h-2 w-full overflow-hidden rounded-full bg-zinc-100 dark:bg-zinc-800">
                {#each split as s (s.key)}<div class="h-full" style="width:{s.share}%;background:{PLATFORM_COLOR[s.key] || '#71717a'}" title="{PLATFORM_LABEL[s.key] || s.key}: {money(s.value)}"></div>{/each}
              </div>
              <ul class="mt-2 flex flex-wrap gap-x-4 gap-y-1 text-xs text-zinc-600 dark:text-zinc-300">
                {#each split as s (s.key)}
                  <li class="inline-flex items-center gap-1.5"><span class="h-2 w-2 rounded-full" style="background:{PLATFORM_COLOR[s.key] || '#71717a'}"></span><PlatformGlyph platform={s.key} class="h-3 w-3" />{money(s.value)}<span class="text-zinc-400">{s.share.toFixed(0)}%</span></li>
                {/each}
              </ul>
            </div>
          {/if}

          <dl class="grid grid-cols-2 gap-2">
            {#if period}
              <div class="rounded-lg bg-zinc-50 p-3 dark:bg-zinc-800/60">
                <dt class="text-[11px] font-medium text-zinc-500">{periodLabel}</dt>
                <dd class="mt-0.5 flex items-baseline gap-1.5 text-lg font-semibold tabular-nums">{money(period.totals.proceeds)}{#if periodDelta !== null}<span class="text-[11px] font-semibold {periodDelta >= 0 ? 'text-emerald-600' : 'text-red-600'}">{fmtPct(periodDelta, 0)}</span>{/if}</dd>
              </div>
            {/if}
            <div class="rounded-lg bg-zinc-50 p-3 dark:bg-zinc-800/60">
              <dt class="text-[11px] font-medium text-zinc-500">Lifetime</dt>
              <dd class="mt-0.5 text-lg font-semibold tabular-nums">{money(ov.lifetime.proceeds)}</dd>
            </div>
            <div class="rounded-lg bg-zinc-50 p-3 dark:bg-zinc-800/60">
              <dt class="text-[11px] font-medium text-zinc-500">Sales, 12 months</dt>
              <dd class="mt-0.5 text-lg font-semibold tabular-nums">{fmtNum(ov.year.sales)}{#if ov.year.refunds}<span class="ml-1.5 text-[11px] font-medium text-red-600">−{ov.year.refunds} refunded</span>{/if}</dd>
            </div>
            <div class="rounded-lg bg-zinc-50 p-3 dark:bg-zinc-800/60">
              <dt class="text-[11px] font-medium text-zinc-500">Average per sale</dt>
              <dd class="mt-0.5 text-lg font-semibold tabular-nums">{avg === null ? '—' : money(avg)}</dd>
            </div>
            {#if !period}
              <div class="rounded-lg bg-zinc-50 p-3 dark:bg-zinc-800/60">
                <dt class="text-[11px] font-medium text-zinc-500">Paying countries</dt>
                <dd class="mt-0.5 text-lg font-semibold tabular-nums">{fmtNum(ov.countries)}</dd>
              </div>
            {/if}
          </dl>
        </div>

        <div class="flex min-w-0 flex-col gap-4 p-5 lg:col-span-3">
          <div class="min-w-0">
            <div class="mb-1 text-xs font-medium text-zinc-500">Proceeds per month</div>
            {#if hasYear}
              <ChartView type="bar" stacked labels={ov.months} series={ov.series.map((s) => ({ key: s.key, label: PLATFORM_LABEL[s.key] || s.label, values: s.values }))} height={190} legend={false} yFormat={(v) => money(v, true)} xUnit="mon" />
            {:else}
              <div class="grid h-[190px] place-items-center rounded-lg border border-dashed border-zinc-200 text-sm text-zinc-400 dark:border-zinc-800">No sales in the last 12 months</div>
            {/if}
          </div>
          <div class="grid gap-2 sm:grid-cols-2">
            {#if ov.last_sale}
              {@const s = ov.last_sale}
              <div class="rounded-lg border border-zinc-100 p-3 dark:border-zinc-800">
                <div class="flex items-center justify-between text-[11px] font-medium text-zinc-500"><span>Last sale</span><span title={fmtDate(s.day)}>{fmtAgo(s.day)}</span></div>
                <div class="mt-1 flex items-center gap-1.5 truncate text-sm font-medium"><PlatformGlyph platform={s.platform} class="h-3.5 w-3.5 text-zinc-400" /><span class="truncate">{productId ? (SALE_KIND_LABEL[s.kind] || s.kind) + ' · ' + s.sku : (s.product || s.app)}</span></div>
                <div class="mt-0.5 flex items-center justify-between gap-2 text-xs text-zinc-500"><span class="truncate">{fmtDate(s.day)} · {countryName(s.country)}</span>{#if s.proceeds !== null}<span class="font-semibold text-emerald-600 tabular-nums dark:text-emerald-400">+{money(s.proceeds)}</span>{/if}</div>
              </div>
            {/if}
            {#if ov.best_month}
              <div class="rounded-lg border border-zinc-100 p-3 dark:border-zinc-800">
                <div class="text-[11px] font-medium text-zinc-500">Best month ever</div>
                <div class="mt-1 text-sm font-medium">{fmtMonth(ov.best_month.month)}</div>
                <div class="mt-0.5 flex items-center justify-between gap-2 text-xs text-zinc-500"><span>{fmtNum(ov.best_month.sales)} {ov.best_month.sales === 1 ? 'sale' : 'sales'}</span><span class="font-semibold text-zinc-800 tabular-nums dark:text-zinc-100">{money(ov.best_month.proceeds)}</span></div>
              </div>
            {/if}
          </div>
        </div>
      </div>
    </section>
  {/if}
{/if}

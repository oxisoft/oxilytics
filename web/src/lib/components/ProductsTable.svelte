<script>
  // Portfolio table on the dashboard (redesigned 2026-12-01 at Alex's request:
  // "crystal clear"). One product per row; the downloads cell carries the
  // number, a bar scaled to the best product and coloured by platform, and the
  // per-platform split, so the eye reads rank, size and mix in one place.
  // Sortable by every numeric column; products with no downloads in the range
  // sink to the bottom and are dimmed instead of competing with real ones.
  import { link } from 'svelte-spa-router';
  import { fmtNum, fmtMoney, fmtCompact, fmtRating, fmtDate, PLATFORM_LABEL, PLATFORM_COLOR, productIcon } from '../format.js';
  import PlatformGlyph from './PlatformGlyph.svelte';
  import Icon from './Icon.svelte';

  // proceeds: product id -> proceeds in `currency` (OL-38), or null when the
  // viewer cannot see revenue or no sales report exists; then no column.
  let { products = [], platform = '', proceeds = null, currency = 'EUR' } = $props();
  const pr = (p) => proceeds?.[String(p.product.id)] || 0;

  const ORDER = ['ios', 'macos', 'android', 'windows'];
  const dl = (p) => (platform ? p.by_platform?.[platform]?.downloads || 0 : p.totals?.downloads || 0);
  const prevDl = (p) => (platform ? null : p.prev?.downloads || 0);
  // Change vs the previous period of the same length. null = nothing to compare.
  function change(p) {
    const cur = dl(p), prev = prevDl(p);
    if (prev === null) return null;
    if (!prev) return cur ? { kind: 'new' } : null;
    return { kind: 'pct', v: ((cur - prev) / prev) * 100 };
  }
  // Ratings are store-specific; the row shows the average over the stores
  // that have one, the per-store values sit in the tooltip.
  const rated = (p) => (p.apps || []).filter((a) => a.rating_avg > 0);
  const rating = (p) => { const r = rated(p); return r.length ? r.reduce((s, a) => s + a.rating_avg, 0) / r.length : null; };
  const split = (p) => ORDER.filter((k) => (platform ? k === platform : true) && (p.by_platform?.[k]?.downloads || 0) > 0)
    .map((k) => ({ k, v: p.by_platform[k].downloads }));
  const platforms = (p) => ORDER.filter((k) => (p.apps || []).some((a) => a.platform === k));
  function daysAgo(s) {
    if (!s) return null;
    const d = Math.floor((Date.now() - new Date(s)) / 86400000);
    return d <= 0 ? 'today' : d === 1 ? 'yesterday' : d < 31 ? d + ' days ago' : fmtDate(s);
  }

  // A store icon URL can go stale; fall back to the letter tile, never a broken image.
  let broken = $state({});

  let sortKey = $state('downloads');
  let sortDir = $state(-1);
  const KEYS = {
    name: (p) => p.product.name.toLowerCase(),
    downloads: dl,
    change: (p) => { const c = change(p); return c === null ? -Infinity : c.kind === 'new' ? Infinity : c.v; },
    crashes: (p) => p.totals?.crashes || 0,
    rating: (p) => rating(p) ?? -1,
    proceeds: pr,
    review: (p) => (p.last_review_at ? new Date(p.last_review_at).getTime() : 0),
  };
  function sortBy(k) {
    if (sortKey === k) sortDir = -sortDir;
    else { sortKey = k; sortDir = k === 'name' ? 1 : -1; }
  }
  const rows = $derived(
    (products || []).toSorted((a, b) => {
      // Empty products always last, whatever the sort.
      const ea = dl(a) === 0, eb = dl(b) === 0;
      if (ea !== eb) return ea ? 1 : -1;
      const x = KEYS[sortKey](a), y = KEYS[sortKey](b);
      return (x < y ? -1 : x > y ? 1 : 0) * sortDir || a.product.name.localeCompare(b.product.name);
    })
  );
  const maxDl = $derived(Math.max(1, ...(products || []).map(dl)));
  const total = $derived((products || []).reduce((s, p) => s + dl(p), 0));
  const active = $derived((products || []).filter((p) => dl(p) > 0).length);
</script>

{#snippet head(key, label, align = 'right')}
  <th class="pt-sort {align === 'right' ? 'text-right' : 'text-left'}" aria-sort={sortKey === key ? (sortDir > 0 ? 'ascending' : 'descending') : 'none'}>
    <button type="button" class="inline-flex items-center gap-1 {align === 'right' ? 'flex-row-reverse' : ''} {sortKey === key ? 'text-zinc-900 dark:text-zinc-100' : ''}" onclick={() => sortBy(key)}>
      {label}<span class="text-[10px] {sortKey === key ? '' : 'opacity-0'}">{sortDir > 0 ? '▲' : '▼'}</span>
    </button>
  </th>
{/snippet}

<div class="card overflow-hidden p-0">
  <div class="flex flex-wrap items-baseline justify-between gap-2 px-5 pb-3 pt-4">
    <h2 class="font-semibold">Products</h2>
    <p class="text-xs text-zinc-500"><span class="font-medium tabular-nums text-zinc-700 dark:text-zinc-300">{fmtNum(total)}</span> downloads · {active} of {(products || []).length} products active{#if platform} · {PLATFORM_LABEL[platform]} only{/if}</p>
  </div>
  <div class="overflow-x-auto">
    <table class="pt w-full text-sm">
      <thead>
        <tr>
          {@render head('name', 'Product', 'left')}
          {@render head('downloads', 'Downloads', 'left')}
          {@render head('change', 'vs prev.')}
          {#if proceeds}{@render head('proceeds', 'Proceeds')}{/if}
          {@render head('crashes', 'Crashes')}
          {@render head('rating', 'Rating')}
          {@render head('review', 'Last review')}
        </tr>
      </thead>
      <tbody>
        {#each rows as p (p.product.id)}
          {@const n = dl(p)}
          {@const c = change(p)}
          {@const r = rating(p)}
          <tr class={n === 0 ? 'pt-empty' : ''}>
            <td class="min-w-[12rem] max-w-[16rem]">
              <a href="/products/{p.product.slug}" use:link class="group flex items-center gap-3">
                {#if productIcon(p) && !broken[p.product.id]}
                  <img src={productIcon(p)} alt="" class="h-9 w-9 shrink-0 rounded-[10px] ring-1 ring-black/5 dark:ring-white/10" loading="lazy" onerror={() => (broken[p.product.id] = true)} />
                {:else}
                  <span class="grid h-9 w-9 shrink-0 place-items-center rounded-[10px] bg-brand-500/10 text-sm font-semibold text-brand-600 ring-1 ring-brand-500/20 dark:text-brand-300">{p.product.name.slice(0, 1)}</span>
                {/if}
                <span class="min-w-0">
                  <span class="line-clamp-2 font-medium leading-snug group-hover:text-brand-600 dark:group-hover:text-brand-300">{p.product.name}</span>
                  <span class="mt-0.5 flex items-center gap-1.5 text-zinc-400">
                    {#each platforms(p) as k}<PlatformGlyph platform={k} class="h-3 w-3" />{/each}
                  </span>
                </span>
              </a>
            </td>
            <td class="min-w-[9.5rem]">
              <div class="flex items-baseline gap-2">
                <span class="text-base font-semibold tabular-nums">{fmtNum(n)}</span>
                {#if split(p).length > 1}
                  <span class="flex items-center gap-2 text-xs text-zinc-500">
                    {#each split(p) as s}<span class="inline-flex items-center gap-1 tabular-nums" title={PLATFORM_LABEL[s.k]}><span class="inline-flex" style="color:{PLATFORM_COLOR[s.k]}"><PlatformGlyph platform={s.k} class="h-3 w-3" /></span>{fmtCompact(s.v)}</span>{/each}
                  </span>
                {/if}
              </div>
              {#if n > 0}<div class="mt-1.5 flex h-1.5 w-full max-w-[11rem] overflow-hidden rounded-full bg-zinc-100 dark:bg-zinc-800" title={split(p).map((s) => `${PLATFORM_LABEL[s.k]}: ${fmtNum(s.v)}`).join(' · ')}>
                {#each split(p) as s}<span class="h-full" style="width:{(s.v / maxDl) * 100}%;background:{PLATFORM_COLOR[s.k]}"></span>{/each}
              </div>{/if}
            </td>
            <td class="text-right">
              {#if c?.kind === 'new'}
                <span class="pill bg-brand-500/10 text-brand-700 dark:text-brand-300">New</span>
              {:else if c && Math.abs(c.v) >= 0.05}
                <span class="pill tabular-nums {c.v > 0 ? 'bg-emerald-500/10 text-emerald-700 dark:text-emerald-400' : 'bg-red-500/10 text-red-700 dark:text-red-400'}">{c.v > 0 ? '↑' : '↓'} {Math.abs(c.v) >= 100 ? Math.round(Math.abs(c.v)) : Math.abs(c.v).toFixed(1)}%</span>
              {:else if c}
                <span class="pill bg-zinc-500/10 text-zinc-500">0%</span>
              {:else}<span class="text-zinc-300 dark:text-zinc-600">·</span>{/if}
            </td>
            {#if proceeds}
              <td class="whitespace-nowrap text-right tabular-nums">
                {#if pr(p)}<span class="font-medium">{fmtMoney(pr(p), currency)}</span>{:else}<span class="text-zinc-300 dark:text-zinc-600">·</span>{/if}
              </td>
            {/if}
            <td class="text-right tabular-nums">
              {#if p.totals?.crashes}<span class="pill bg-amber-500/10 text-amber-700 dark:text-amber-400"><Icon name="alert" class="h-3 w-3" />{fmtNum(p.totals.crashes)}</span>
              {:else}<span class="text-zinc-300 dark:text-zinc-600">0</span>{/if}
            </td>
            <td class="whitespace-nowrap text-right" title={rated(p).map((a) => `${PLATFORM_LABEL[a.platform]}: ${fmtRating(a.rating_avg)} (${fmtNum(a.rating_count || 0)})`).join('\n')}>
              {#if r !== null}
                <span class="inline-flex items-center gap-1 font-medium tabular-nums"><span class="text-amber-400">★</span>{fmtRating(r)}</span>
                {#if rated(p).length > 1}<div class="mt-0.5 flex justify-end gap-2 text-[11px] text-zinc-400">{#each rated(p) as a}<span class="inline-flex items-center gap-0.5"><PlatformGlyph platform={a.platform} class="h-2.5 w-2.5" />{fmtRating(a.rating_avg)}</span>{/each}</div>{/if}
              {:else}<span class="text-zinc-300 dark:text-zinc-600">·</span>{/if}
            </td>
            <td class="whitespace-nowrap text-right text-xs text-zinc-500" title={p.last_review_at ? fmtDate(p.last_review_at) : ''}>
              {#if p.last_review_at}{daysAgo(p.last_review_at)}{:else}<span class="text-zinc-300 dark:text-zinc-600">·</span>{/if}
            </td>
          </tr>
        {:else}
          <tr><td colspan={proceeds ? 7 : 6} class="py-10 text-center text-zinc-400">No products yet. <a href="/products" use:link class="underline">Link your store apps</a></td></tr>
        {/each}
      </tbody>
    </table>
  </div>
</div>

<style>
  .pt :global(th) { padding: 0.6rem 0.75rem; font-size: 11px; font-weight: 600; letter-spacing: 0.04em; text-transform: uppercase; color: rgb(113 113 122); border-bottom: 1px solid rgb(228 228 231); white-space: nowrap; }
  :global(.dark) .pt :global(th) { border-color: rgb(39 39 42); }
  .pt :global(th button) { text-transform: inherit; letter-spacing: inherit; }
  .pt :global(td) { padding: 0.75rem 0.75rem; vertical-align: middle; border-bottom: 1px solid rgb(244 244 245); }
  :global(.dark) .pt :global(td) { border-color: rgb(39 39 42 / 0.6); }
  .pt :global(th:first-child), .pt :global(td:first-child) { padding-left: 1.25rem; }
  .pt :global(th:last-child), .pt :global(td:last-child) { padding-right: 1.25rem; }
  .pt :global(tbody tr:last-child td) { border-bottom: 0; }
  .pt :global(tbody tr:hover td) { background: rgb(250 250 250); }
  :global(.dark) .pt :global(tbody tr:hover td) { background: rgb(39 39 42 / 0.35); }
  .pt :global(tr.pt-empty) { opacity: 0.5; }
  .pill { display: inline-flex; align-items: center; gap: 0.25rem; border-radius: 9999px; padding: 0.125rem 0.5rem; font-size: 12px; font-weight: 600; }
</style>

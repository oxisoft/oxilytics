<script>
  // Payouts (OL-38 S3): what each store reported as earned per (fiscal)
  // month, next to the daily sales proceeds of the same days, so a gap
  // between the two stands out. Revenue accounts only.
  import { link } from 'svelte-spa-router';
  import { api } from '../lib/api.js';
  import { session } from '../lib/session.svelte.js';
  import { fmtMoney } from '../lib/format.js';
  import Skeleton from '../lib/components/Skeleton.svelte';

  const STORE_LABEL = { appstore: 'App Store', googleplay: 'Google Play' };

  let data = $state(null);
  let error = $state('');
  let store = $state('');

  async function load() {
    error = '';
    try {
      data = await api.get('/revenue/payouts' + (store ? '?store=' + store : ''));
    } catch (e) {
      data = null;
      error = e?.message || 'Could not load payouts';
    }
  }

  $effect(() => { if (session.canViewRevenue) { store; load(); } });

  // Months newest first, store-wide totals first, per-app rows under them.
  const months = $derived.by(() => {
    const out = [];
    const byKey = new Map();
    for (const r of data?.rows || []) {
      const k = r.month + '|' + r.store;
      let m = byKey.get(k);
      if (!m) {
        m = { month: r.month, store: r.store, from: r.period_from, to: r.period_to, totals: [], apps: [] };
        byKey.set(k, m);
        out.push(m);
      }
      (r.app_id ? m.apps : m.totals).push(r);
    }
    return out;
  });

  // Carried payout check (store.Settle): stores pay on settlement, so a
  // month's difference that a later report pays is not an error.
  function check(m) {
    return (data?.checks?.[m.store] || []).find((c) => c.month === m.month) || null;
  }

  function checkText(c) {
    if (!c) return '';
    switch (c.state) {
      case 'match': return 'Matches daily sales';
      case 'paid_later': return 'Difference paid later, in ' + c.ref;
      case 'settles': return 'Includes sales from ' + c.ref + ' paid in this report';
      case 'open': return 'Difference not paid yet, expected in a later report';
      case 'mismatch': return 'Not settled by later reports';
      default: return '';
    }
  }

  function gap(r) {
    const d = r.amount - r.sales_proceeds;
    return Math.abs(d) < 0.01 ? null : d;
  }
</script>

<div class="mb-4 flex flex-wrap items-center justify-between gap-2">
  <h1 class="text-lg font-semibold">Payouts</h1>
  <div class="flex items-center gap-2 text-sm">
    <label for="payout-store" class="text-zinc-500">Store</label>
    <select id="payout-store" class="input w-auto py-1" bind:value={store}>
      <option value="">All</option>
      <option value="appstore">App Store</option>
      <option value="googleplay">Google Play</option>
    </select>
  </div>
</div>

{#if !session.canViewRevenue}
  <p class="card text-sm text-zinc-500">Your account cannot see revenue. An admin can switch it on in Settings, Users.</p>
{:else if error}
  <p class="card text-sm text-red-600">{error}</p>
{:else if !data}
  <Skeleton rows={4} />
{:else if !months.length}
  <div class="card text-sm text-zinc-500">
    <p>No payout reports yet.</p>
    <p class="mt-1">Apple publishes a fiscal month's Financial report some weeks after it ends; Google Play writes earnings files once there are sales. They are picked up by the daily sync. <a href="/" use:link class="underline">Back to the dashboard</a></p>
  </div>
{:else}
  <p class="mb-3 text-xs text-zinc-500">Reported by the store per fiscal month, after commission and tax, in the payout currency. "Daily sales" sums the daily sales reports over the same days; stores pay on settlement, so a sale late in one month is often paid in the next report: the line under each month says where a difference went. A difference no later report settles is highlighted. Converted total in {data.currency} uses the rate of the period's last day.</p>
  <div class="space-y-4">
    {#each months as m (m.month + m.store)}
      <div class="card overflow-x-auto p-0">
        <div class="flex flex-wrap items-baseline justify-between gap-2 px-4 pt-3">
          <h2 class="font-medium">{m.month} <span class="text-sm font-normal text-zinc-500">{STORE_LABEL[m.store] || m.store}</span></h2>
          <span class="text-xs text-zinc-500">{m.from} to {m.to}</span>
        </div>
        {#if check(m)}
          <p class="px-4 pt-1 text-xs {check(m).state === 'mismatch' ? 'text-amber-600' : 'text-zinc-500'}">{checkText(check(m))}</p>
        {/if}
        <table class="table mt-2">
          <thead><tr><th>App</th><th>Currency</th><th class="text-right">Units</th><th class="text-right">Reported</th><th class="text-right">Daily sales</th><th class="text-right">Difference</th><th class="text-right">In {data.currency}</th></tr></thead>
          <tbody>
            {#each [...m.totals, ...m.apps] as r}
              <tr>
                <td class={r.app_id ? 'pl-6' : 'font-medium'}>{r.app_id ? (r.app || 'App #' + r.app_id) : 'All apps'}</td>
                <td>{r.currency}</td>
                <td class="text-right tabular-nums">{r.units}</td>
                <td class="text-right tabular-nums">{fmtMoney(r.amount, r.currency)}</td>
                <td class="text-right tabular-nums">{fmtMoney(r.sales_proceeds, r.currency)}</td>
                <td class="text-right tabular-nums {gap(r) === null ? 'text-zinc-400' : 'text-amber-600'}">{gap(r) === null ? '—' : fmtMoney(gap(r), r.currency)}</td>
                <td class="text-right tabular-nums">{r.app_id ? '' : fmtMoney(r.amount_rc, data.currency)}</td>
              </tr>
            {/each}
          </tbody>
        </table>
      </div>
    {/each}
  </div>
{/if}

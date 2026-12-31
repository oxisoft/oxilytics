<script>
  // Portfolio Sales page (OL-39): every product's money in one place.
  import { onMount } from 'svelte';
  import { api, qs } from '../lib/api.js';
  import { filter } from '../lib/filter.svelte.js';
  import SalesDetails from '../lib/components/SalesDetails.svelte';

  let products = $state([]);
  onMount(async () => {
    filter.load(); try { products = await api.get('/products' + qs({ from: filter.from, to: filter.to })); } catch {} });
</script>

<div class="mb-3">
  <h1 class="text-lg font-semibold">Sales</h1>
  <p class="text-sm text-zinc-500">Paid downloads, in-app purchases, subscriptions and refunds from the store sales reports. Proceeds are what the store pays after its commission and tax.</p>
</div>
<SalesDetails {products} showPlatform />

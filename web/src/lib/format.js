export function fmtNum(n) {
  if (n === null || n === undefined) return '—';
  return new Intl.NumberFormat('en', { maximumFractionDigits: 0 }).format(n);
}

export function fmtCompact(n) {
  if (n === null || n === undefined) return '—';
  return new Intl.NumberFormat('en', { notation: 'compact', maximumFractionDigits: 1 }).format(n);
}

// Money in the reporting currency. Whole units once the number is big enough
// that cents are noise; compact (12.3K) only where space is tight.
export function fmtMoney(n, currency = 'EUR', compact = false) {
  if (n === null || n === undefined || !isFinite(n)) return '—';
  const o = { style: 'currency', currency, maximumFractionDigits: Math.abs(n) >= 1000 ? 0 : 2 };
  if (compact) { o.notation = 'compact'; o.maximumFractionDigits = 1; }
  try { return new Intl.NumberFormat('en', o).format(n); }
  catch { return n.toFixed(2) + ' ' + currency; }
}

export function fmtPct(n, digits = 1) {
  if (n === null || n === undefined || !isFinite(n)) return '—';
  const s = (n > 0 ? '+' : '') + n.toFixed(digits) + '%';
  return s;
}

export function fmtRating(n) {
  if (n === null || n === undefined) return '—';
  return Number(n).toFixed(2);
}

export function fmtDate(s) {
  if (!s) return '—';
  const d = new Date(s);
  if (isNaN(d)) return s;
  return d.toLocaleDateString('en', { year: 'numeric', month: 'short', day: 'numeric' });
}

export function fmtDateTime(s) {
  if (!s) return '—';
  const d = new Date(s);
  if (isNaN(d)) return s;
  return d.toLocaleString('en', { year: 'numeric', month: 'short', day: 'numeric', hour: '2-digit', minute: '2-digit' });
}

export function fmtDuration(from, to) {
  if (!from) return '—';
  const ms = (to ? new Date(to) : new Date()) - new Date(from);
  if (ms < 1000) return '<1s';
  const s = Math.floor(ms / 1000);
  if (s < 60) return s + 's';
  const m = Math.floor(s / 60);
  if (m < 60) return m + 'm ' + (s % 60) + 's';
  const h = Math.floor(m / 60);
  return h + 'h ' + (m % 60) + 'm';
}

export function ago(s) {
  if (!s) return 'never';
  const diff = (Date.now() - new Date(s)) / 1000;
  if (diff < 60) return 'just now';
  if (diff < 3600) return Math.floor(diff / 60) + ' min ago';
  if (diff < 86400) return Math.floor(diff / 3600) + ' h ago';
  return Math.floor(diff / 86400) + ' d ago';
}

export const PLATFORM_LABEL = { ios: 'iOS', macos: 'macOS', android: 'Android', windows: 'Windows' };
// Platform colours shared by charts and tables (indigo/amber/emerald/pink differ in
// lightness too, so they survive greyscale and red-green colour blindness).
export const PLATFORM_COLOR = { ios: '#6366f1', macos: '#f59e0b', android: '#10b981', windows: '#ec4899' };

export const STORE_LABEL = { appstore: 'App Store', googleplay: 'Google Play', msstore: 'Microsoft Store' };
export const STORE_PLATFORMS = { appstore: ['ios', 'macos'], googleplay: ['android'] };

// Which store actually reports which metric.
//
// The stores do not publish the same things, so a headline total can silently
// mean "one platform only":
//   - Google Play's install reports have NO updates column at all.
//   - Apple's Installation and Deletion report is published WEEKLY and only for
//     apps with enough volume, so deletions are near-absent for a small
//     portfolio.
//   - Active devices is a Play concept; Apple has no equivalent.
// Presenting those side by side as portfolio totals invites a false comparison
// ("uninstalls are an Android problem") when the truth is "the other store
// never told us". Metrics are still shown — hiding data would be worse — but
// the UI labels which stores stand behind each number.
export const METRIC_STORES = {
  downloads: ['appstore', 'googleplay'],
  updates: ['appstore'],
  uninstalls: ['googleplay'],
  active_devices: ['googleplay'],
  crashes: ['appstore', 'googleplay'],
  anrs: ['googleplay'],
  reviews: ['appstore', 'googleplay'],
};

// Stores that are configured AND cover this metric, given /setup/status.
export function metricCoverage(metric, setup) {
  const stores = METRIC_STORES[metric] || [];
  const configured = Object.entries(setup?.stores || {})
    .filter(([, v]) => v.configured)
    .map(([k]) => k);
  if (!configured.length) return { partial: false, stores: [] };
  const covering = stores.filter((s) => configured.includes(s));
  // Partial only when a configured store is missing from the metric — with a
  // single store configured there is nothing to mislead anyone about.
  return { partial: configured.length > 1 && covering.length < configured.length, stores: covering };
}

// A product's icon, falling back to the first store app that has one.
//
// Most products have no icon_url of their own — it is an optional override —
// so the product list and dashboard showed a grey placeholder while the detail
// page, which already applied this fallback inline, showed the real icon. Same
// product, different icon depending on the screen. Keep the rule in one place.
// Stores publish a day's numbers with a delay, so the newest buckets of a
// series often read 0 only because the data is still pending (Alex
// 2026-12-01). Drop zero buckets at the very END only, where the sum over all
// series is 0; zeros in the middle are real and stay. `cut` lets another series
// (crashes) end on the same bucket as downloads.
export function lastDataIndex(s) {
  if (!s?.buckets?.length) return -1;
  for (let i = s.buckets.length - 1; i >= 0; i--) {
    if ((s.series || []).some((x) => (x.values?.[i] || 0) > 0)) return i;
  }
  return -1;
}
export function trimPending(s, cut = lastDataIndex(s)) {
  if (!s?.buckets || cut < 0 || cut >= s.buckets.length - 1) return s;
  return { ...s, buckets: s.buckets.slice(0, cut + 1), series: s.series.map((x) => ({ ...x, values: x.values.slice(0, cut + 1) })) };
}

// Full country name from an ISO 3166 alpha-2 code via the browser's own data
// (Intl, no lookup table, nothing fetched). Falls back to the code.
let regionNames;
export function countryName(code) {
  if (!code || code.length !== 2) return code || '';
  try {
    regionNames ??= new Intl.DisplayNames(['en'], { type: 'region' });
    return regionNames.of(code.toUpperCase()) || code;
  } catch { return code; }
}

export function productIcon(row) {
  if (!row) return null;
  const p = row.product || row;
  if (p.icon_url) return p.icon_url;
  return (row.apps || []).find((a) => a.icon_url)?.icon_url || null;
}

// Sales kinds as stored in sales_days.kind (OL-38), for labels and badges.
export const SALE_KIND_LABEL = { paid_app: 'Paid app', iap: 'In-app purchase', sub_start: 'New subscription', sub_renewal: 'Renewal', refund: 'Refund' };

// "today", "yesterday", "12 days ago", "3 months ago" for an ISO day.
export function fmtAgo(day, now = new Date()) {
  if (!day) return '';
  const d = Math.round((Date.UTC(now.getUTCFullYear(), now.getUTCMonth(), now.getUTCDate()) - Date.parse(day + 'T00:00:00Z')) / 86400000);
  if (isNaN(d)) return '';
  if (d <= 0) return 'today';
  if (d === 1) return 'yesterday';
  if (d < 45) return d + ' days ago';
  const m = Math.round(d / 30.4);
  return m < 12 ? m + ' months ago' : Math.round(d / 365) + (Math.round(d / 365) === 1 ? ' year ago' : ' years ago');
}

// "Oct 2026" from "2026-10" or "2026-10-01".
export function fmtMonth(m) {
  if (!m) return '';
  const d = new Date(m.slice(0, 7) + '-01T00:00:00Z');
  return isNaN(d) ? m : d.toLocaleDateString('en', { month: 'short', year: 'numeric', timeZone: 'UTC' });
}

// "2 Dec to 31 Dec 2026" for a from/to pair of ISO days.
export function fmtDateRange(from, to) {
  const o = { day: 'numeric', month: 'short', timeZone: 'UTC' };
  const f = new Date(from + 'T00:00:00Z'), t = new Date(to + 'T00:00:00Z');
  if (isNaN(f) || isNaN(t)) return `${from} to ${to}`;
  const sameYear = f.getUTCFullYear() === t.getUTCFullYear();
  return `${f.toLocaleDateString('en', sameYear ? o : { ...o, year: 'numeric' })} to ${t.toLocaleDateString('en', { ...o, year: 'numeric' })}`;
}

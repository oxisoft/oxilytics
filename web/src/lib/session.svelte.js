// Global session state (Svelte 5 runes in a .svelte.js module).
class Session {
  user = $state(null);
  loaded = $state(false);
  setupRequired = $state(false);
  version = $state(null);
  setup = $state(null);

  get isAdmin() { return this.user?.role === 'admin'; }
  // Revenue is admin-only unless an admin switched it on for this viewer
  // (OL-38). The server enforces it; this only hides what would 403.
  get canViewRevenue() { return this.isAdmin || !!this.user?.view_revenue; }
  get authenticated() { return !!this.user; }

  set(user) { this.user = user; this.loaded = true; }
  clear() { this.user = null; this.loaded = true; }
}

export const session = new Session();

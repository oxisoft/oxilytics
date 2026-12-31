-- +goose Up
-- Sales and revenue (OL-38, v1.1.0).
--
-- Only aggregates are stored: no order ids, no buyer data. One row per app,
-- day, country, SKU, kind and currency; refunds are their own negative rows,
-- never deletions, so a month always adds up to what the store reported.
-- Amounts are totals for the row (units x per-unit price), in the row's own
-- currency; proceeds_rc is the same proceeds in the server's reporting
-- currency at the ECB rate of the day (NULL until a rate is known).
CREATE TABLE sales_days (
    app_id            INTEGER NOT NULL REFERENCES apps(id) ON DELETE CASCADE,
    day               TEXT NOT NULL,
    country           TEXT NOT NULL,
    sku               TEXT NOT NULL,
    kind              TEXT NOT NULL CHECK (kind IN ('paid_app','iap','sub_start','sub_renewal','refund')),
    currency          TEXT NOT NULL,
    units             INTEGER NOT NULL DEFAULT 0,
    customer_price    REAL NOT NULL DEFAULT 0,
    customer_currency TEXT NOT NULL DEFAULT '',
    proceeds          REAL NOT NULL DEFAULT 0,
    proceeds_rc       REAL,
    source            TEXT NOT NULL,
    updated_at        TEXT NOT NULL,
    PRIMARY KEY (app_id, day, country, sku, kind, currency)
);
CREATE INDEX sales_days_day ON sales_days(day);

-- What a store actually paid for a month (Apple Finance, Play Earnings).
-- app_id NULL = the store-wide total for that month. month is the store's
-- (fiscal) month; period_from..period_to are its exact days, so the sales of
-- the same days can be summed and compared against what was paid.
CREATE TABLE payouts_months (
    store       TEXT NOT NULL CHECK (store IN ('appstore','googleplay')),
    month       TEXT NOT NULL,
    period_from TEXT NOT NULL DEFAULT '',
    period_to   TEXT NOT NULL DEFAULT '',
    app_id      INTEGER REFERENCES apps(id) ON DELETE CASCADE,
    currency    TEXT NOT NULL,
    units       INTEGER NOT NULL DEFAULT 0,
    amount      REAL NOT NULL,
    source     TEXT NOT NULL,
    updated_at TEXT NOT NULL
);
CREATE UNIQUE INDEX payouts_months_key ON payouts_months(store, month, COALESCE(app_id, 0), currency);

-- ECB daily reference rates: 1 EUR = rate units of currency.
CREATE TABLE fx_rates (
    day      TEXT NOT NULL,
    currency TEXT NOT NULL,
    rate     REAL NOT NULL,
    PRIMARY KEY (day, currency)
);

INSERT INTO settings(key, value, updated_at) VALUES
  ('sales.reporting_currency', 'EUR', strftime('%Y-%m-%dT%H:%M:%SZ','now')),
  ('sales.fx_fetch', 'true', strftime('%Y-%m-%dT%H:%M:%SZ','now'));

-- +goose Down
DELETE FROM settings WHERE key IN ('sales.reporting_currency', 'sales.fx_fetch');
DROP TABLE fx_rates;
DROP TABLE payouts_months;
DROP TABLE sales_days;

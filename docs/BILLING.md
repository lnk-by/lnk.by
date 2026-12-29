# Billing

How lnk.by decides **what a customer pays**: plan prices in several currencies, plans a customer
composes from priced features, special plans and prices for one customer, promo codes, monthly vs
annual billing, and the payment provider that takes the money.

Status: **phases 2 (foundations) and 3 (custom plans) implemented** — see *Implementation notes* at the
end for what was built and where it differs from this design. Phases 4–5 are design only.
Read `ENTITLEMENTS.md` first: it describes what a plan *grants*.
This document adds what a plan *costs*. The two stay separate: entitlements never look at prices,
and billing never decides a capability by itself; it only chooses which plan an organization is on.

## Goals

1. Standard plans (Free, Starter, Pro, Enterprise) with a monthly and an annual price.
2. An organization admin **composes a custom plan** from priced features and may change it at any
   time; the price follows.
3. A superadmin may **publish** a custom plan for everyone, under a separate "Custom plans"
   section (or later as a standard plan), and may create a **special plan** for one organization.
4. A superadmin may give one organization a **personal price**: a percent off, an amount off, or a
   fixed price that ignores the computed one.
5. **Promo codes** with a percent discount, a redeem window, a duration, and limits.
6. Prices in **more than one currency**, set by hand per currency, never converted automatically.
7. **Pluggable payment providers** behind one interface; a fake provider for development.

Not goals (yet): tax calculation (left to the provider), invoices as PDF, usage-based (metered)
billing, a customer-facing billing history beyond a simple list.

## Terms

| Term | Meaning |
|------|---------|
| **Billing account** | Who pays: an organization, or an independent (org-less) user. Below, "organization" stands for both. |
| **Plan** | A row in `plan`: a name, prices, who sees and edits it, and (through `def:org:N`) the capabilities it grants. |
| **Feature price** | The price of one value of one capability, e.g. "500 short links: $3/month". |
| **List price** | A plan's price before any discount, for one currency and one billing period. |
| **Subscription** | An organization's current plan, currency, period, the price it agreed to, and its renewal date. |
| **Adjustment** | A superadmin's personal price for one organization (percent, amount, or fixed). |
| **Promo code** | A code a customer enters for a percent discount. |
| **Money** | An integer amount in minor units (cents, agorot) plus an ISO-4217 currency code. Never a float. |

## Who sees and edits a plan

There are no plan *kinds*. Every plan in the existing `plan` table has the same shape, and a few
columns say who it belongs to, who sees it, who edits it, and how it is priced:

| Column | Values | Meaning |
|--------|--------|---------|
| `owner_org_id` | NULL / an organization | NULL = a platform plan; otherwise the organization it was made for |
| `audience` | `owner` / `everyone` | who sees it on the plans page (superadmins always see every plan) |
| `editors` | `owner` / `superadmin` | who may change it: the owner organization's admins, or superadmins only (superadmins can always edit) |
| `section` | `main` / `more` | where an `everyone` plan appears: the main row of plan cards, or the collapsed **Custom plans** section |
| `pricing` | `composed` / `fixed` | price = the sum of its options' feature prices, or a price set by hand (`plan_price`) |

One rule ties them: an `everyone` plan is edited by superadmins only (`audience = everyone` ⇒
`editors = superadmin`), because other organizations may be paying for it.

What used to be the kinds is now just a combination:

| Was | `owner_org_id` | `audience` | `editors` | `section` | `pricing` |
|-----|---------------|-----------|----------|----------|----------|
| standard (Free, Starter, Pro…) | NULL | everyone | superadmin | main | fixed |
| custom (from the composer) | the org | owner | owner | — | composed |
| published | NULL or the org | everyone | superadmin | more | composed or fixed |
| special (for one customer) | the org | owner | superadmin | — | fixed or composed |

So a plan moves along a path just by changing these columns, without copying: an organization's
custom plan → published (`audience = everyone`, `editors = superadmin`, `section = more`, and a
name) → standard (`section = main`, and usually `pricing = fixed` to give it a bundle discount).
The organization that composed it stays subscribed to the same plan throughout.

- **The owner is shown to superadmins only.** Publishing a plan doesn't reveal which organization
  composed it; a superadmin may also clear `owner_org_id` when publishing.
- **The plans page** shows the `main` plans by price, then "Your plan" (the plan the organization is
  on, if it isn't one of those), then the plans the organization owns, then the collapsed
  **Custom plans** section with the `more` plans, then **Build your own**.
- `plan.plan` stays the integer key. The seeded plans keep 0–3; new plans take ids from a sequence
  starting at 1000, so the `def:org:N` / `def:usr:N` naming convention still works for every plan
  and resolution code doesn't change. The number no longer means "higher = more"; order is by `sort`
  and price.
- **An organization's edit makes a new plan.** When an owner organization changes its plan in the
  composer, the change is saved as a new plan row (same owner, same access) and the subscription
  moves to it, immediately or at renewal (see *Changing plans*). The old row is kept, so the price
  lock holds and a superadmin can always see exactly what the organization agreed to. Once a plan is
  published it is edited by superadmins only; the organization that composed it changes its own
  plan through **Customize** (below), which never touches the public one.
- **A superadmin's edit applies in place**, as plan editing works today: changing a plan's limits
  affects everyone on it at once. Changing its **price** does not affect current subscribers until
  their renewal (price lock).
- The composer can also start **from any visible plan**: "Customize" copies its options into a new
  plan owned by the organization.

## Feature prices

Every capability that may be sold has a list of **options**, each with a monthly price per currency.
A capability with no options can't be chosen in the composer and simply inherits from `root`.

```sql
CREATE TABLE feature_option (
    feature     VARCHAR(64) NOT NULL,   -- entitlement column, e.g. 'max_short_urls'
    value       VARCHAR(128) NOT NULL,  -- the capability value, as text: '500', '-1', 'true', '3', '30d,90d,365d,never'
    label       VARCHAR(64),            -- optional display text, e.g. 'Unlimited'
    sort        INT NOT NULL DEFAULT 0,
    PRIMARY KEY (feature, value)
);

CREATE TABLE feature_price (
    feature      VARCHAR(64)  NOT NULL,
    value        VARCHAR(128) NOT NULL,
    currency     VARCHAR(3)   NOT NULL,
    amount_minor INT          NOT NULL,   -- monthly price of this option
    PRIMARY KEY (feature, value, currency),
    FOREIGN KEY (feature, value) REFERENCES feature_option ON DELETE CASCADE
);
```

**Why a list of options rather than a price per unit:** real prices are not linear ("unlimited" has no
unit count; 10,000 links shouldn't cost 20 × 500 links), and a short list of steps is easier to choose
from than a free number. Examples:

| Feature | Options (monthly, USD) |
|---------|------------------------|
| `max_short_urls` | 25 free · 500 $3 · 10,000 $12 · unlimited $40 |
| `stats_level` | 1 free · 2 $2 · 3 $5 |
| `qr_stats` | off free · on $2 |
| `link_passwords` | off free · on $2 |
| `audit_days` | 0 free · 30 days $2 · 365 days $6 · unlimited $12 |
| `max_upload_mb` | 10 MB free · 25 MB $1 · 50 MB $2 · 100 MB $4 |
| `storage_mb` | 100 MB free · 1 GB $2 · 10 GB $6 · 100 GB $20 · unlimited $40 |
| `max_api_tokens` | 0 free · 2 $3 · 10 $8 · unlimited $20 |
| `custom_keys` | off free · on $2 |

The composed price is the sum of the chosen options. Every composable feature must have a free
option equal to the `root` value, so an empty composition costs 0 and equals the Free plan.

Not composable (no options): `max_owned_organizations` (a per-user limit, not an organization's) and
`max_blocked_attempts` (a safety setting, not a product feature).

**Bundle discount.** A standard plan's price is set by hand. The Plan catalog shows next to it what the
same limits would cost when composed ("composed: $24 · you charge $19 · customers save 21%") and warns
when a standard plan costs *more* than its composition, since that would make the composer the better deal.

## Prices and currencies

`plan.price_cents` / `plan.currency` are replaced by a price table:

```sql
CREATE TABLE plan_price (
    plan          INT        NOT NULL REFERENCES plan ON DELETE CASCADE,
    currency      VARCHAR(3) NOT NULL,
    monthly_minor INT        NOT NULL,
    annual_minor  INT,                  -- NULL = monthly × 12 × (1 − annual discount)
    PRIMARY KEY (plan, currency)
);
```

- **Currencies are explicit price lists.** A currency is offered only when every standard plan and
  every feature option has a price in it. Nothing is converted; ₪39 is a price someone chose.
  Launch with USD only; adding ILS later is data, not code.
- **Prices shown include VAT where the local market expects it** (Israel). That is a property of the
  price list (`currency_setting.prices_include_tax`), handed to the provider at checkout.
- **Annual discount**: a system setting, default **17 %**, shown as "2 months free". A plan may set its
  own annual price instead (`annual_minor`). Composed plans use the system discount.
- **Rounding**: every percentage is applied in minor units, rounded half-up, at each step of the
  calculation below.

### Choosing the currency

1. On the plans page (from the menu, the upgrade buttons, or during signup) a currency switcher
   shows the currencies that have price lists; it is hidden while there is only one.
2. The default is the first that's known: the organization's country (`expected_country`), the
   request's geo country, the browser's language, then USD.
3. Changing it only re-renders prices. Nothing is stored.
4. **The first payment locks it**: the subscription's currency becomes the organization's billing
   currency. The switcher is then disabled ("Billed in ₪ · contact support to change"). A superadmin
   may change it; it takes effect at the next renewal.
5. An organization that never pays has nothing locked.

## Personal price (adjustment)

A superadmin may set one adjustment per organization:

```sql
CREATE TABLE price_adjustment (
    org_id       UUID PRIMARY KEY REFERENCES organization ON DELETE CASCADE,
    kind         VARCHAR(8) NOT NULL CHECK (kind IN ('percent','amount','fixed')),
    percent      INT,          -- kind = percent: 1..100
    amount_minor INT,          -- kind = amount (off) or fixed (the price)
    currency     VARCHAR(3),   -- for amount / fixed; must equal the subscription currency
    period       VARCHAR(8),   -- fixed: 'month' or 'year'; NULL = both via the annual rule
    valid_until  TIMESTAMPTZ,  -- NULL = no end
    note         TEXT,         -- internal, never shown to the customer
    created_by   UUID NOT NULL,
    created_at   TIMESTAMPTZ NOT NULL DEFAULT now()
);
```

The customer sees "Special price" and the resulting amount, never the note.

## Promo codes

```sql
CREATE TABLE promo_code (
    code            VARCHAR(32) PRIMARY KEY,  -- stored upper-case; matched case-insensitively
    description     TEXT NOT NULL,
    percent         INT  NOT NULL CHECK (percent BETWEEN 1 AND 100),
    redeem_from     TIMESTAMPTZ,              -- when the code can be entered; NULL = open
    redeem_until    TIMESTAMPTZ,
    duration_count  INT,                      -- how long the discount lasts once redeemed...
    duration_unit   VARCHAR(5) CHECK (duration_unit IN ('day','month')),  -- ...NULL count = for ever
    applies_on      VARCHAR(8) NOT NULL CHECK (applies_on IN ('signup','any')),
    max_redemptions INT,                      -- "the first N customers"; NULL = no limit
    plans           INT[],                    -- eligible plans; NULL = any
    period          VARCHAR(5),               -- 'month' / 'year' / NULL = either
    active          BOOLEAN NOT NULL DEFAULT true,
    created_by      UUID NOT NULL,
    created_at      TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE TABLE promo_redemption (
    code        VARCHAR(32) NOT NULL REFERENCES promo_code,
    org_id      UUID NOT NULL REFERENCES organization ON DELETE CASCADE,
    redeemed_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    ends_at     TIMESTAMPTZ,                  -- redeemed_at + duration; NULL = for ever
    PRIMARY KEY (code, org_id)                -- one use per organization
);
```

Rules:

- **Free months** are a 100 % code with a duration in months: no separate code type.
- **Signup codes** can only be entered while creating the account or the organization's first
  subscription; `any` codes at any checkout or plan change.
- **One code at a time** per organization. Entering a new one while another is running replaces it
  (after a confirmation that names what is lost).
- **Not combined with a fixed price.** An organization with a `fixed` adjustment can't redeem codes.
- `max_redemptions` is checked and the redemption inserted in one transaction, so the limit holds
  under concurrent signups.
- **Apply by link**: `…/signup?promo=XMAS2026` and `…/plan?promo=XMAS2026` prefill the code. A
  promo campaign is then just a lnk.by short link to that URL, with its own analytics.
- Superadmin screen: list, create, edit, deactivate (never delete a redeemed code), and per code the
  number of redemptions and the total discount given.

Later: batches of single-use codes, referral codes (both sides get a discount).

## Calculating the price

For one organization, plan, currency and period, at a given moment:

1. **List price**: the plan's `plan_price` (`pricing = fixed`) or the sum of its options'
   `feature_price` (`pricing = composed`). Annual: `annual_minor`, else monthly × 12 × (1 − discount).
2. **Adjustment** (if any, and not expired): `fixed` replaces the price and ends the calculation;
   `percent` and `amount` reduce it.
3. **Promo** (if redeemed, still running, and eligible): its percent off the result of step 2.
4. **Floor**: when both an adjustment and a promo apply, the total discount is capped at the system
   setting `max_combined_discount` (value to be chosen). A single discount on its own, including a
   100 % promo, is not capped.
5. Never below 0.

The result is a **quote**: list price, each discount line, and the final amount. The quote is what
the plans page and the composer display, what checkout charges, and what the subscription stores.

## Subscriptions

```sql
CREATE TABLE subscription (
    id               UUID PRIMARY KEY,
    org_id           UUID NOT NULL UNIQUE REFERENCES organization ON DELETE CASCADE,
    plan             INT  NOT NULL REFERENCES plan,
    currency         VARCHAR(3) NOT NULL,
    period           VARCHAR(5) NOT NULL CHECK (period IN ('month','year')),
    status           VARCHAR(10) NOT NULL,   -- trialing | active | past_due | canceled
    quote            JSONB NOT NULL,         -- the locked price: list, discount lines, final amount
    period_start     TIMESTAMPTZ NOT NULL,
    period_end       TIMESTAMPTZ NOT NULL,   -- renewal date
    trial_plan       INT REFERENCES plan,    -- while trialing: the plan granted; reverts to `plan`
    trial_end        TIMESTAMPTZ,
    pending_plan     INT REFERENCES plan,    -- a downgrade waiting for period_end
    pending_period   VARCHAR(5),
    provider         VARCHAR(16) NOT NULL,   -- 'fake', later a real one
    provider_ref     VARCHAR(128),           -- the provider's customer / payment-method reference
    cancel_at_end    BOOLEAN NOT NULL DEFAULT false,
    updated_at       TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE TABLE payment (
    id           UUID PRIMARY KEY,
    org_id       UUID NOT NULL REFERENCES organization ON DELETE CASCADE,
    subscription UUID REFERENCES subscription ON DELETE SET NULL,
    kind         VARCHAR(10) NOT NULL,   -- initial | renewal | proration | refund
    amount_minor INT NOT NULL,
    currency     VARCHAR(3) NOT NULL,
    quote        JSONB NOT NULL,
    status       VARCHAR(10) NOT NULL,   -- pending | succeeded | failed
    provider_ref VARCHAR(128),
    created_at   TIMESTAMPTZ NOT NULL DEFAULT now()
);
```

`organization.plan` stays the pointer that entitlements read. Billing is the only writer of it for
paying organizations; the self-service `PUT /organizations/:id/plan` (today any org admin can switch
plan for free) becomes superadmin-only, and customers change plan through checkout.

### Price lock

The subscription keeps its `quote` until `period_end`. Catalog price changes, adjustment changes and
promo expiry take effect at the next renewal, when a new quote is computed. (Later: email the customer
before a renewal whose price goes up.)

### Changing plans

- **Upgrade** (new quote is higher): takes effect at once. The customer pays the difference for the
  rest of the period (proration by remaining days), and the new quote is locked.
- **Downgrade** (new quote is lower): stored as `pending_plan` and applied at `period_end`. Until then
  the organization keeps what it paid for.
- **Monthly → annual**: an upgrade (charged now). **Annual → monthly**: at the end of the year.
- A custom-plan edit is one of the two, by its new quote.
- **Limits below current usage** (e.g. 50 links allowed, 80 exist): nothing is deleted; creating new
  items is refused until usage drops, the same as limits already work.

### Trials

A superadmin may start a trial: `trial_plan` (e.g. Pro) for N days, after which the organization
returns to `plan`. Nothing is charged during the trial. Whether plans offer trials on their own at
signup is a later decision.

### Renewal and failed payments

A renewal loop runs like the stats purge (`RunPurgeLoop`): every hour it picks subscriptions whose
`period_end` has passed and:

1. applies `pending_plan` / `pending_period`, ends an expired trial, cancels if `cancel_at_end`;
2. computes the new quote (catalog price, adjustment, promo as of now);
3. charges it through the provider (idempotency key = subscription + period);
4. on success: moves the period forward. On failure: `past_due`, retries after 1, 3 and 7 days, the
   customer sees a banner; after the last retry the organization moves to the Free plan (data is kept,
   limits apply as for any downgrade).

In the Lambda deployment the same function runs from a scheduled event.

A customer's cancellation (`cancel_at_end`) is honoured at the renewal date when active, and at the next
retry when past due: a cancelled past-due subscription is **not charged again**; it ends and the organization
moves to Free (`plan.changed` reason "subscription canceled").

**Renewal dates follow the UTC calendar.** `Period.AddTo` adds a month (or a year) to the renewal date in
UTC, whatever the server's time zone, so every deployment computes the same dates and DST never shifts them
by an hour. Production runs on AWS Lambda (UTC), where this is what it always was. On a standalone server in
another zone the calendar day can differ from the local one: a checkout at 00:30 Berlin time on 1 March is
28 February 23:30 UTC, so its period ends on **28 March** 23:30 UTC (not 1 April local). A month added to
the 29th–31st follows Go's `AddDate` normalization (31 January + 1 month = 3 March; no clamping to the
month's last day). Before #188 the arithmetic used the server's local calendar, so on a server not running
in UTC an existing subscription's next renewal date may move once by about a day (for example
2026-03-31T22:30Z → 2026-05-01T22:30Z instead of 2026-04-30T22:30Z); later renewals are stable.

### Late payment results

A charge can stay **pending** (an invoice paid by bank transfer) and report its outcome later through
`HandleEvent`. By then the subscription may have ended — a fixed term reached (also one shortened while the
payment was pending), the customer's cancellation at a retry, a superadmin's refund-and-cancel, the last
failed retry — or have moved on (renewed by another payment, or ended and bought again with a new checkout,
which reuses the subscription row). A renewal payment is matched to the renewal it was charged for by its
idempotency key (subscription : renewal date : attempt).

When the payment's subscription is no longer active or past due, or (a renewal) its renewal date is no longer
the one the payment paid for:

- the **payment is still finalized** as the provider reported it (`succeeded` / `failed`), so the money records
  are truthful;
- the **subscription and the organization's plan are not touched**: no renewal, no reactivation, no retry
  scheduled, no `past_due` on an ended row; the same holds for an upgrade (proration) payment;
- a **succeeded** one is flagged for a refund: its `message` is *"Paid after the subscription ended; nothing
  was applied. Refund this payment."* (shown in the payment's details and the status tooltip on the Payments
  screen) and it is audited as `billing.payment_after_end` (system actor `billing`, result `failure`, with the
  amount and the subscription's status).

It is **not refunded automatically**. A refund moves money through the provider and can fail; the cases are
rare (a pending method plus an ending in the same few days); and a superadmin may prefer to restore the
subscription instead (for example a term shortened by mistake). The payment is refundable as any other, with
the existing **Refund…** action. A notification to superadmins belongs with the planned billing notifications
(not built).

## Payment providers

lnk.by owns the subscription, the price and every discount. A provider only takes money. Changing
provider doesn't touch any of the rules above. Several providers can be configured at once; geo rules pick
the ones a checkout offers (below).

Built in: the fake provider (development), **Paddle** (below), **PayPal**
([payments/PAYPAL.md](payments/PAYPAL.md)), and the Israeli **Cardcom** and **Tranzila**
([payments/ISRAEL.md](payments/ISRAEL.md)). Each is offered only when its environment is set.

```go
package payment

type Money struct {
    AmountMinor int64
    Currency    string // ISO 4217
}

type Provider interface {
    Name() string
    // StartCheckout returns a URL on the provider's page where the customer enters card details
    // and pays the first amount. The result arrives by webhook.
    StartCheckout(ctx context.Context, req CheckoutRequest) (Checkout, error)
    // Charge charges a saved payment method: renewals and proration. IdempotencyKey is required.
    Charge(ctx context.Context, req ChargeRequest) (Result, error)
    // Refund returns (part of) a succeeded payment; IdempotencyKey is required. Returns the refund's ref.
    Refund(ctx context.Context, req RefundRequest) (string, error)
    // ParseWebhook verifies the provider's signature and translates the call into an Event.
    ParseWebhook(r *http.Request) (Event, error)
}
```

`CheckoutRequest` carries the organization, the quote, the customer's email and country, the
success and cancel URLs, and whether prices include tax. `Event` is one of `checkout.succeeded`,
`checkout.failed`, `payment.succeeded`, `payment.failed`, `refund.succeeded`, with our payment id.

**Selection** (since 0066): several providers can be configured at once, and geo rules choose which ones a
checkout offers. A subscription remembers its provider, so changing the rules only affects new subscriptions.
See "The provider registry", "Geo rules" and "Billing country" below.

### The provider registry

Providers register by name from their package's `init` (`payment.Register(name, factory)`); the server and
the API lambda import them (blank imports in `server/main.go` and `aws/api/main.go`) and build them all at
startup with `payment.BuildRegistry`:

- A factory returns `payment.ErrNotConfigured` (possibly wrapped) when none of its settings is present: the
  provider is simply not offered. Any other error means it is **misconfigured** (some settings present, some
  missing or wrong) and **startup fails**.
- The fake provider is always available **unless `BILLING_LIVE=true`**.
- `PAYMENT_PROVIDER` still works: it names the **default provider** (empty = `fake` when not live). It must be
  configured, or startup fails.
- **`BILLING_LIVE=true`**: a real provider in test mode (`Test()` true — Paddle with
  `PADDLE_ENVIRONMENT=sandbox`) refuses to start, and so does a deployment whose `PAYMENT_PROVIDER` is empty,
  `fake`, or not a configured live provider.
- Startup logs every configured provider (and warns about test ones), and warns about geo rules none of
  whose providers is configured.

Every code path that moves money for an existing subscription or payment — renewals (the loop), upgrades
(proration), refunds (the billing manager), late results, fixed-term renewals, the webhook — looks the
provider up **by the name stored on the subscription / payment** (`billing.providerFor`). When that provider
is no longer configured, the action fails with a clear conflict ("billed through the payment provider X,
which is not configured on this server") instead of using another provider.

Webhooks: one route per provider, `POST /billing/webhook/:provider` (e.g. `/billing/webhook/paddle`); an
unconfigured name is 404. Answers: **200** for an applied event and for one the provider's `ParseWebhook`
returns as `payment.ErrIgnored` (verified, but nothing for lnk.by: an event type not used, an object lnk.by
didn't create) — so the provider stops redelivering; **400** when verification fails; **404** when the payment
is not known (yet — e.g. a renewal charge whose database transaction has not committed); **5xx** on a
transient failure. On 404/5xx providers retry. The request gets a 25-second deadline (`ParseWebhook` may call
the provider's API with the request context) and `ParseWebhook` never runs inside a database transaction.

Optional interfaces a provider may implement (all additive to `payment.Provider`):

| Interface | What for |
|---|---|
| `payment.Describer` (`DisplayName()`, `Methods()`) | its name and typical methods at checkout; otherwise the built-in description of its name (`payment.InfoOf`; `payment.Describe` overrides it) |
| `payment.ScheduleSyncer` (`SyncSchedule(ctx, providerRef, nextRenewal *time.Time)`) | a provider whose saved method lives in a provider-side subscription with its own schedule (Paddle): billing calls it after a subscription starts, renews, changes period or ends (nil) |
| `payment.ClientConfigurer` (`ClientConfig()`) | public browser settings for a checkout page on lnk.by (`GET /billing/providers/:provider/client-config`) |

Extra fields: `CheckoutRequest.AppBaseURL` (the web app's origin), `Period`, `WebhookURL` (the absolute
`<API base>/billing/webhook/<name>`; the API base is `API_BASE_URL`, else the origin the request reached) and
`Language` (the customer's UI language from `Accept-Language`); `Event.PaymentRef` (the provider's id of this
payment, stored on the payment row — used later by `Refund` — when it differs from `ProviderRef`, which for
`checkout.succeeded` is the saved method stored on the subscription; empty = `ProviderRef`, as before).
Event `refund.failed` (`payment.RefundFailed`, `PaymentID` = our refund's id): a refund the provider accepted
was later rejected; billing marks the refund `failed` with the message, the payment becomes refundable again
by that amount, the Referral bonus follows, and it is audited as `billing.refund_failed`. A subscription ended
by "refund and cancel" stays ended (a superadmin decides).

**Abandoned checkouts.** A hosted payment page may never report that the customer left. The renewal loop
marks a first payment still pending 24 hours after the checkout started as failed ("Checkout expired …",
`billing.ExpireCheckouts`). A success that arrives later follows "Late payment results": the payment is
finalized as succeeded, flagged *"Paid after the subscription ended; nothing was applied. Refund this
payment."*, audited as `billing.payment_after_end`, and no subscription starts.

**A pending renewal is charged once.** While a renewal attempt's charge is still pending (its result arrives as
an event), the loop does not charge that attempt again; it looks again a day later.

**Provider references** may carry card tokens (Cardcom, Tranzila keep a token in a query-string reference).
The billing manager's JSON and CSV show them through `payment.MaskRef` ("saved card …1234" for anything
query-string-like, composite or long; plain ids such as `txn_…` / `sub_…` as they are), and they are never
logged.

### Geo rules

The platform setting `billing.provider_rules` (JSON, edited in **System settings → Payment providers**;
`GET`/`PUT /billing/provider-rules`, superadmin, audited as `billing.provider_rules_changed`):

```json
{ "rules": [ { "country": "IL", "providers": ["cardcom", "tranzila", "paypal"] } ], "default": ["paddle"] }
```

That is also the built-in default while the setting is absent. A billing country (ISO-3166 alpha-2) gets the
providers of its rule, in order, **keeping only configured ones**; when none of them is configured, the default
list (configured ones); when none of those either, `PAYMENT_PROVIDER`'s provider; when not live, the fake
provider. On a live deployment with nothing usable the checkout fails with "payments are not available for
this billing country yet". Saving refuses unknown provider names, invalid or repeated countries and empty
rules. A stored value that no longer parses (a provider removed from the code) falls back to the default with a
warning.

The editor lists every provider lnk.by knows (registered or described) with its status: configured (and test
or live), not configured, or not built into this server.

### Billing country

At checkout of a first paid plan the dialog asks for the **billing country**, pre-filled by
`GET /billing/payment-options` (the request's geo country through the usual client-IP / edge-header
detection, else the organization's expected country, else the browser language). Changing it reloads the
providers offered. With more than one, the customer picks one (radio buttons with the provider's name and its
typical methods, e.g. Paddle: "Card, PayPal, Apple Pay, Google Pay"); with one there is no choice. `POST
/billing/checkout` takes `billingCountry` and `provider`; the server checks that the provider is offered for
that country. The country is stored on the first payment and on the subscription it starts
(`payment.billing_country`, `subscription.billing_country`, migration `0066_payment_providers.sql`; NULL for
older rows). Upgrades and renewals don't ask: they use the subscription's provider.

### The fake provider

- `StartCheckout` returns a lnk.by page, `/billing/fake/checkout/:id`, showing the amount with
  **Pay** and **Decline** buttons. Pay is what "always works" means; Decline tests the failure path.
- `Charge` succeeds unless the organization has the fake "decline renewals" switch on (superadmin,
  development only), to test retries and the fall back to Free.
- `Refund` succeeds (no money moves) unless the test switch `payment.FakeFailRefunds` is on (tests only).
- Its "webhooks" are direct calls; no network.
- The UI shows a "Test payments" badge at checkout.
- **It refuses to start when `BILLING_LIVE=true`**, which production deployments set. A missing real
  provider in production is then a startup error, not free plans.

### Paddle

`shared/payment/paddle`, name `paddle`. Paddle Billing (https://developer.paddle.com) is a **merchant of
record**: it sells to the customer, collects VAT / sales tax worldwide, handles chargebacks and pays lnk.by
out. It offers card, PayPal, Apple Pay and Google Pay in its checkout. Only stdlib HTTP; no SDK.

**The mapping.** lnk.by owns the renewal schedule and the price, but Paddle only charges a saved method through
a Paddle subscription. We keep **our renewal loop as the source of truth** and use the Paddle subscription only
as the vault of the payment method:

| lnk.by | Paddle |
|---|---|
| First payment (`StartCheckout`) | `POST /transactions` with one **non-catalog recurring price** (our quote's amount, our period, a non-catalog product) and `custom_data` `{lnk_payment_id, lnk_org_id, lnk_kind: checkout}` on the transaction and the price; `checkout.url` = `<app>/billing/paddle/checkout`, so the payment link is `<app>/billing/paddle/checkout?_ptxn=txn_…`. That web page loads Paddle.js with the client-side token (`GET /billing/providers/paddle/client-config`) and opens the checkout of the transaction; on completion it returns to `/plan?checkout=success`. Paying creates a Paddle subscription |
| `checkout.succeeded` | `transaction.completed` (with `subscription_id`) or `subscription.created` → our subscription's `provider_ref` = `sub_…`, the payment's = `txn_…` |
| Renewal / upgrade (`Charge`) | `POST /subscriptions/{sub}/charge` with `effective_from: immediately`, a **one-time non-catalog price** of the amount, `custom_data` `{lnk_payment_id, lnk_kind: charge}` on the price, `on_payment_failure: prevent_change`. Returns **pending**; `transaction.completed` → `payment.succeeded`, `transaction.payment_failed` → `payment.failed`. A decline Paddle reports at once (`400 subscription_payment_declined`) is a failed result |
| Keeping Paddle's own renewal away (`SyncSchedule`) | after every start, renewal, period change: `PATCH /subscriptions/{sub}` `next_billed_at` = our renewal date + 21 days (more than the 1/3/7-day retry window), `proration_billing_mode: do_not_bill`; when ours ends: `POST /subscriptions/{sub}/cancel` `effective_from: immediately` |
| Refund | `POST /adjustments` `action: refund` on the payment's transaction: `type: full` when the amount equals the item's subtotal, else `partial` with the item id. The reason carries `[lnk.by refund <our refund id>]`, which makes a retry find its adjustment (`GET /adjustments?transaction_id=…`; Paddle has no idempotency keys) and maps `adjustment.updated` back to our refund |
| Refund rejected | `adjustment.updated` with status `rejected` / `reversed` → `refund.failed` |
| Webhook | `Paddle-Signature: ts=…;h1=…` — HMAC-SHA256 of `ts:rawbody` with the destination's secret, any `h1` may match (secret rotation), timestamps older than 5 minutes rejected |

Why this mapping: the alternative — letting Paddle renew on its own schedule and pushing every quote change into
the Paddle subscription ahead of time — would split the source of truth (pending downgrades, promo expiry, the
annual discount, fixed terms, retries and catalog price changes would all need pre-renewal syncing, and Paddle's
renewal would race our loop by minutes). One-time charges keep every amount computed by our quote engine at
the moment we charge, correlate exactly through our payment id, and reuse the existing pending/late-result
handling. Costs: the Paddle subscription shows a misleading "next payment" in Paddle's customer emails/portal
(the recurring price from checkout, 21 days after our renewal), and if `SyncSchedule` fails for weeks Paddle
bills the old price on its own: that transaction (`origin: subscription_recurring`) is not applied, it is logged
as a warning and must be refunded in Paddle.

**Taxes.** `PADDLE_TAX_MODE` (`account_setting` by default — Paddle's per-currency "prices include tax"
setting; `external` adds tax on top of our price; `internal` includes it). `PADDLE_TAX_CATEGORY` (default
`standard`; `saas` needs Paddle's approval of the category).

**Configuration** (env, secrets never logged):

| Variable | |
|---|---|
| `PADDLE_API_KEY` | API key (Paddle > Developer tools > Authentication). Sandbox keys start `pdl_sdbx_`, live `pdl_live_`. Permissions: transaction write/read, subscription write/read, adjustment write/read |
| `PADDLE_WEBHOOK_SECRET` | the notification destination's secret key |
| `PADDLE_CLIENT_TOKEN` | client-side token (Developer tools > Authentication > Client-side tokens; `test_…` / `live_…`), public: the checkout page sends it to Paddle.js |
| `PADDLE_ENVIRONMENT` | `sandbox` (Test(): "Test payments", refused when `BILLING_LIVE=true`) or `production`. Required |
| `PADDLE_TAX_MODE`, `PADDLE_TAX_CATEGORY` | optional, above |
| `PADDLE_API_BASE` | optional override of the API base (tests) |

None set → not offered. Some set → startup fails. A key or token of the other environment → startup fails.

**Setup (sandbox first):**

1. Create a sandbox account at https://sandbox-vendors.paddle.com/signup.
2. Developer tools > Authentication: create an API key with the permissions above → `PADDLE_API_KEY`; create a
   client-side token → `PADDLE_CLIENT_TOKEN`.
3. Checkout > Checkout settings: set the **default payment link** to `<APP_BASE_URL>/billing/paddle/checkout`
   (in production the domain must first be approved: Paddle > Settings > Website approval; the sandbox needs no
   approval). Without it Paddle returns no checkout URL and the checkout fails with a clear error.
4. Developer tools > Notifications: **New destination**, URL `<API base>/billing/webhook/paddle`
   (`API_BASE_URL`, e.g. `https://api.lnk.by/billing/webhook/paddle`; locally a public tunnel to the server),
   events: `transaction.completed`, `transaction.payment_failed`, `subscription.created`,
   `adjustment.updated`. Copy its secret key → `PADDLE_WEBHOOK_SECRET`.
5. Env: the four variables above with `PADDLE_ENVIRONMENT=sandbox`; restart. The log says
   `payment provider configured provider=paddle test=true`.
6. System settings → Payment providers: Paddle shows as configured (test). The default rules already route
   every country but IL to Paddle.
7. End to end: choose a paid plan with a non-IL billing country, pay on the Paddle checkout with a test card
   (https://developer.paddle.com/concepts/payment-methods/credit-debit-card — `4242 4242 4242 4242`, any name,
   any future expiry, any CVC; `4000 0038 0000 0446` asks for 3-D Secure; `4000 0000 0000 0002` is declined).
   The plan applies when `transaction.completed` arrives. Then: superadmin "Renew now" (with a test provider)
   bills a one-time charge. To test a failed renewal, check out with `4000 0027 6000 3184` ("initial success,
   subsequent decline"). A refund from the billing manager creates an adjustment (sandbox refunds are approved
   automatically every ten minutes).
8. Production: a live account (business verification), domain approval, the same steps with live keys,
   `PADDLE_ENVIRONMENT=production`, `PAYMENT_PROVIDER=paddle` (or another live provider), `BILLING_LIVE=true`.

**To verify in the sandbox** (marked `TODO(sandbox)` in the code — can't be checked without an account):

- whether `transaction.completed` of a checkout carries `subscription_id` (otherwise `subscription.created`
  completes the checkout) and whether the subscription's `custom_data` is copied from the transaction;
- that an immediate one-time charge with `on_payment_failure: prevent_change` answers
  `400 subscription_payment_declined` on a decline, and whether a declined charge leaves the Paddle subscription
  `past_due` (Paddle then refuses further charges and `next_billed_at` changes until it is settled);
- that `next_billed_at` accepts a date more than one billing cycle ahead (a monthly Paddle subscription after
  an upgrade to annual), and the error code of canceling an already canceled subscription;
- the partial refund's tax treatment with `PADDLE_TAX_MODE=account_setting`, and the `transaction_id` /
  `action` filters of `GET /adjustments`;
- the time from charge to `transaction.completed` (a renewal stays `past_due` until it arrives; a webhook that
  races the renewal transaction's commit gets 404 and is redelivered — the sandbox retries only 3 times in
  about two minutes, live up to 60 times over two days).

## Who may do what

| Action | Who |
|--------|-----|
| Edit feature options and prices, plan prices, annual discount, combined-discount cap | superadmin |
| Create, edit and delete any plan; change who sees and edits a plan (publish, make standard, make special) | superadmin |
| Set or remove a personal price; start a trial; change a locked currency | superadmin |
| Manage promo codes | superadmin |
| Compose plans for the organization and change those with `editors = owner`; choose plan, currency, period; check out; cancel | organization admin |
| Enter a promo code | organization admin (or the user at signup) |
| See the organization's plan, price and payments | organization admins; members see the plan name only |

Every price, adjustment, promo and plan change is recorded in a `billing_audit` table: who, when,
what, old and new value.

## API (sketch)

Customer side:

- `GET /billing/catalog?currency=` → plans visible to the caller (`audience = everyone`, plus their
  organization's own), feature options with prices, currencies offered, the default currency.
- `POST /billing/quote` → the quote for `{plan | composition, currency, period, promo}`; no side effects.
- `POST /billing/checkout` → starts checkout for a quote; returns the provider URL, or applies at once
  when the amount is 0 or the change is a downgrade.
- `GET /billing/subscription` · `POST /billing/subscription/cancel` · `GET /billing/payments`.
- `POST /billing/webhook/:provider` → provider events (no auth; signature checked by `ParseWebhook`).

Superadmin side:

- `PUT /billing/features/:feature/options` — options and their prices.
- `PUT /plans/:plan/prices` — a plan's prices per currency.
- `PUT /plans/:plan/access` — `ownerOrgId`, `audience`, `editors`, `section`, `pricing`, name: publish,
  make standard, or create a special plan (`POST /plans` with an owner and `editors = superadmin`).
- `POST /billing/plans` — an organization admin saves a composed plan (owner = their organization).
- `PUT /organizations/:id/price-adjustment` · `DELETE …` — personal price.
- `POST /organizations/:id/trial` — start a trial.
- `GET/POST/PUT /billing/promo-codes`, `GET /billing/promo-codes/:code/redemptions`.
- `GET/PUT /billing/settings` — annual discount, combined-discount cap, currencies offered.

## UI

- **Plan page** (`/plan`): currency switcher and Monthly / Annual toggle ("2 months free"); standard
  plan cards; "Your plan"; collapsed "Custom plans"; **Build your own**; promo code field; the current
  subscription with its renewal date and pending change.
- **Composer**: one row per feature with its options as a segmented control or a select, the running
  total, and "a standard plan with these limits would cost less" when one does.
- **Checkout**: the quote line by line (list price, special price, promo, annual saving, total), then
  the provider's page.
- **Plan catalog** (superadmin): per plan, prices per currency and the composed-price comparison;
  a new **Feature prices** tab; a new **Promo codes** screen; **Billing settings** in System settings.
- **Organization detail** (superadmin): subscription, payments, personal price, trial, currency.

## Migration from today

- `plan` gets `owner_org_id`, `audience`, `editors`, `section`, `pricing`, `sort`. Existing rows become
  `NULL, everyone, superadmin, main, fixed`.
- `plan.price_cents` / `plan.currency` move to `plan_price` (USD) and are dropped in a later migration.
- Organizations on a paid plan today have no subscription. They stay as they are (treated as granted
  by a superadmin) until they go through checkout; a superadmin can move them.
- `PUT /organizations/:id/plan` becomes superadmin-only.

## Phases

1. **This document.**
2. **Foundations** (implemented): money, `plan_price`, feature options and prices, the annual discount,
   the quote, subscriptions with the price lock, the payment interface and the fake provider, checkout,
   the renewal loop. The plans page switches to checkout.
3. **Custom plans** (implemented): the composer, plan access (publish, make standard, special plans).
4. **Discounts**: personal prices, promo codes, trials.
5. **A real provider**.

## Open questions

- The value of `max_combined_discount`.
- Which currencies at launch (USD only, or USD + ILS).
- Which real provider (see the provider comparison: a merchant of record such as Paddle or Lemon
  Squeezy handles VAT and sales tax; Stripe is cheaper but leaves tax filing to us; Israeli gateways
  issue local tax invoices).
- Whether plans offer self-service trials at signup.
- Independent (org-less) users: billed the same way through `customer.plan`, or required to create an
  organization before paying.

## Implementation notes (phase 2)

Code: `shared/payment` (Money, the Provider interface, `PAYMENT_PROVIDER` selection, the fake provider),
`shared/service/billing` (price lists, feature prices, settings, the quote, subscriptions, checkout,
events, renewals), `shared/httpapi/billing.go` (routes), migration `0037_billing.sql`. Web: `/plan`,
`/billing/fake/checkout/:id`, the past-due banner, and the Plan catalog's prices, **Feature prices** and
**Billing settings** tabs.

Configuration: `PAYMENT_PROVIDER` (empty = `fake`), `BILLING_LIVE=true` on production (a test provider
then refuses to start: the server and the API lambda exit), `BILLING_RENEWAL_INTERVAL` (default `1h`;
`0`/`off` disables the loop, like `STATS_PURGE_INTERVAL`).

Where it differs from the design above, and why:

- **Extra columns.** `subscription` has `retry_count` and `next_retry_at` (the retry schedule) and
  `created_at`; `payment` has `provider`, `idempotency_key` (unique: subscription + renewal date +
  attempt, so a retry never charges twice and each retry is a new provider call), `message` (the
  provider's failure reason), `created_by` and `updated_at`. A dev-only table `billing_fake_decline`
  holds the fake provider's "decline renewals" switch.
- **Provider interface.** Adds `Test() bool` (drives the "Test payments" badge and the `BILLING_LIVE`
  refusal). For a later manual-invoice provider: `Checkout.URL` may be empty with a `Message`, `Charge`
  may return `pending`, and the outcome arrives as an `Event`. A pending renewal marks the subscription
  past due and looks again a day later. Providers register by name (`payment.Register`).
- **The fake checkout page** is a web-app route (`/billing/fake/checkout/:id`); its data and Pay /
  Decline go through authenticated endpoints (`GET /billing/fake/checkouts/:id`, `POST …/pay`,
  `POST …/decline`, admins of the payment's organization only). The fake provider has no webhooks
  (`POST /billing/webhook/fake` → 400), so nobody can mark a payment paid without signing in.
- **Upgrades of a paid subscription** charge the saved payment method (`Charge`) and apply at once; only
  a first paid plan goes to the provider's page.
- **Rounding.** Each percentage step rounds the *discount* half-up in minor units; the price is what is
  left (so the quote lines always add up to the total).
- **Proration.** By whole days: the days left in the period (a started day counts) over the period's
  length. Same period: `(new − old) × left / length`. Monthly → annual: the new year starts today and
  the unused part of the month is credited (`old × left / length`).
- **Choosing the current plan again** while a downgrade or cancellation is scheduled drops it (change
  kind `resume`); there is also `POST /billing/subscription/resume`.
- **Past due.** Plan changes are refused until the payment is settled (cancelling still works). Retries
  happen at renewal date + 1, 3 and 7 days; after the third failed retry the subscription is
  `canceled` and the organization moves to plan 0 (Free).
- **Downgrading to a free plan** ends the subscription at the renewal date (no $0 renewals).
- **Currency lock** holds while the subscription is live (active / past due). After it ends, the
  organization may pick another offered currency. Changing a locked currency (superadmin) is phase 4.
- **The quote engine already does the adjustment, promo and cap arithmetic** (with tests); in phase 2
  their inputs are always empty (`discountsFor` is the hook).
- **Billing settings** are platform settings (`billing.annual_discount_percent`,
  `billing.max_combined_discount`, `billing.currencies`), so they also appear in System settings. `PUT
  /billing/settings` refuses a currency some plan has no price in; the generic settings screen doesn't,
  but the catalog offers only currencies whose price list is complete.
- **Default currency**: the organization's `expected_country`, the request's geo country, the browser's
  language, then USD — mapped to a currency through a small country → currency table, and only if
  that currency is offered.
- **Old price columns.** `plan.price_cents` / `currency` are kept and mirror the USD (else first) price
  when prices are saved; `PUT /plans/:plan` no longer changes them; `POST /plans` also writes the new
  plan's first `plan_price`. A later migration drops them.
- **Extra endpoints**: `GET /billing/plan-prices`, `GET /billing/composition?currency=` (the Plan
  catalog's comparison), `GET /billing/features` (public, for the future composer), and the superadmin
  dev switches `PUT /billing/fake/decline/:orgId` and `POST /billing/fake/renew/:orgId` (make the
  renewal, or the next retry, due now; test providers only).

Not built yet (beyond phases 3–5): `billing_audit`, `currency_setting.prices_include_tax` (checkout
passes `false`), the renewal loop as a scheduled Lambda (the API lambda only checks the provider at
startup), billing independent (org-less) users, emails about renewals, failed payments and refunds. (Refunds
themselves are built: see "Refunds".)

## Implementation notes (phase 3)

Code: migration `0038_plan_access.sql` (the access columns and `plan_id_seq`), `shared/service/entitlement/access.go`
(access, `ListPlans`, `SetAccess`, creating and updating composed plans), `shared/service/billing/compose.go`
(validation, the composed price, versions, Customize, cheaper plans, the plans-page catalog, `SetPlanAccess`),
routes in `shared/httpapi/billing.go` / `httpapi.go`. Web: `/plan` (sections), `/plan/compose` (the composer:
`?from=N` = Customize, `?edit=N` = change the organization's own plan), and the Plan catalog's filters
(standard / custom plans / organizations' plans / special) and access fields.

Endpoints: `POST /billing/plans` (save a new composed plan), `PUT /billing/plans/:plan` (change one),
`DELETE /billing/plans/:plan` (an unused draft), `GET /billing/plans/:plan/composition` (a visible plan as
options), `POST /billing/quote` with `choices` instead of `plan` (an unsaved composition), and the superadmin
`PUT /plans/:plan/access`. `POST /plans` takes the access fields and, without `plan`, the next id from 1000.

Where it differs from the design above, and why:

- **`plan.replaced_by`** (extra column): when an edit makes a new version, the old row points at it. The plans
  page hides an organization's replaced versions unless it is still on them (or has them scheduled), and marks
  the newer one "New version"; the Plan catalog shows "Replaced by level N".
- **`owner_org_id` has no foreign key.** Plans are history (payments and locked quotes name them), so they
  outlive a deleted organization; and a key would make `TRUNCATE organization CASCADE` empty the plan table.
  A plan whose owner is gone is seen by superadmins only.
- **What "in use" means** (then an edit is a new plan): any organization or user is on it, any subscription has
  it as its plan, scheduled plan or trial plan, or any payment was ever made for it. Otherwise the draft is
  changed in place (and may be deleted).
- **Moving the subscription** is not part of saving: the composer's **Save and choose** saves, then shows the
  usual quote and checks the new plan out (upgrade now and prorated; downgrade at renewal). A version saved
  but not chosen stays among the organization's plans as a draft.
- **The composed price** is each value's option price; if that option was removed since, the cheapest priced
  option covering the value. A composed plan has no price in a currency some of its options aren't priced
  in. Composed plans always use the system annual discount.
- **Composed bundles** hold every composable feature's value explicitly (also the free ones), in both
  `def:org:N` and `def:usr:N`; non-composable features stay NULL (inherit from `root`). New composed plans get
  `section = more`, so publishing them defaults to the Custom plans section.
- **Visibility is enforced** in the catalog, quote, checkout, Customize and `GET /plans`: a plan for the owner
  only answers 404 to everyone else (an organization may still see and renew the plan it is on, or has
  scheduled). On the plans page superadmins see what their active organization sees (plus the owner); every
  plan is in the Plan catalog.
- **Currencies.** Only fixed-priced plans for everyone must have a price in an offered currency; composed and
  owner-only plans don't block offering a currency.
- **Switching a plan to a fixed price** without a price list seeds one from its composed price in every
  currency the composition is complete in (then edit it by hand); it is refused when nothing can be priced.
- **"A standard plan costs less"** lists plans for everyone (either section) that cover every chosen option and
  cost less per month than the composition, cheapest first; the composer offers to choose one instead.
- **Customize** picks, per feature, the smallest option covering the plan's value; when no option covers it,
  the largest is chosen and the feature is named in the composer.
- **Superadmins in the composer** change only their active organization's plans; published plans are edited
  in place in the Plan catalog (limits at once, price at renewal), as before.

## Referral bonus hooks

Billing tells the Referral bonus (`docs/REFERRALS.md`) about every succeeded payment that (re)prices a
subscription — first payment, upgrade, renewal: `referral.OnPaidTx` in the same transaction — and about a
subscription that ends (`referral.OnSubscriptionEndedTx` in `end`). The renewal loop also runs the referral
job (`referral.RunDue`). Billing never reads bonuses: plans, quotes and the composer use plan bundles only.

## Billing manager (superadmin)

The screen is called **Payments** in the UI. One screen for every payment across organizations — for development and QA with the fake provider today,
and for support and finance in production. Superadmin only: hidden from the navigation for everyone else,
and the API answers 403.

- **Where:** *Administration → Payments* (`/admin/payments`; the old `/admin/billing` redirects, keeping the
  query). On the Organizations screen each organization has a **💳 Payments** button next to **⚡ Limits**;
  it opens the same screen as `/admin/payments?org=<id>`, which also shows the organization's current
  subscription on top (plan, status, price and period, current period and renewal date, a scheduled change,
  cancel-at-period-end, retry state, provider and provider reference). While the fake provider is active
  (a test provider — the same condition as on `/plan`), that card also has the superadmin test controls
  **Renew now (test)** / **Retry the payment now (test)** and **Decline renewals (test)** (the shared
  `FakeProviderControls` component, the same endpoints as on the org's plan page); after each action the
  card and the payment list reload.
- **Table:** date, organization, who paid (email), plan, type (first payment / renewal / upgrade / refund),
  amount, status, provider, period. Date and amount sort (header click); the row under the headers filters;
  50 rows a page. A row opens its details: the quote line by line, the failure message, the provider
  reference, payment / subscription / organization / user ids, refunds (below). "Paid: …" sums the **succeeded** payments of
  the whole filtered set per currency (refunds count negative). **Export CSV** downloads the filtered set.
- **Who paid:** `payment.created_by` — the admin who checked out. Renewals are charged by the renewal loop
  and have no user ("automatic renewal"); a deleted account also shows none.
- **Plan and period** come from the payment's own quote (what it bought, under the name it had then), so
  later renames or plan versions don't rewrite history.

API (`shared/httpapi/billing_admin.go`, `shared/service/billing/admin.go`):

- `GET /admin/payments` — filters `from`, `to` (date or RFC 3339; a `to` date is inclusive), `org` (an
  organization id, or a name substring), `user` (payer's email or name substring), `status`, `kind`,
  `provider`, `currency`, `plan`, `minAmount` / `maxAmount` (minor units, inclusive); `sort=date|amount`,
  `order=asc|desc`; `limit` (≤ 200, default 50) and `offset`. Answers `{payments, total, limit, offset,
  summary}`; each payment carries `amountMinor` + `currency` and `amount` (major units, e.g. `"9.00"`).
- `GET /admin/payments.csv` — the same filters, every row (UTF-8 with a BOM; text cells are protected
  against spreadsheet formulas). The export is recorded in the audit log (`billing.payments_exported`).
- `GET /admin/organizations/:id/subscription` — `{subscription | null, provider, fakeDeclines?}`, including
  `providerRef` (the provider's customer / payment-method reference — lnk.by never stores card data);
  `fakeDeclines` only while a test provider is active.
- `POST /admin/payments/:id/refunds` — see "Refunds" below.

No migration: the list joins `payment` → `organization` / `customer` and uses `idx_payment_org` for one
organization; the platform-wide list scans `payment`, which is fine at today's volume. Add
`payment (created_at DESC)` when it grows past ~10⁵ rows.

To see data with the fake provider: as an org admin buy a plan on `/plan` and pay (or decline) on the test
checkout page; as a superadmin use "Renew now (test)" and "Decline renewals (test)" on that org's plan page
or on *Organizations → 💳 Payments* (or `POST /billing/fake/renew/:orgId`) to add renewal and failed
payments.

## Refunds

Superadmin only (the API answers 403 to everyone else). Migration `0054_payment_refunds.sql`.

- **What can be refunded:** a **succeeded** first payment, renewal or upgrade (proration). Not a pending or
  failed payment, and not a refund. Full, or partial: any amount > 0 up to what is left — the payment's
  amount less its succeeded and pending refunds; several partial refunds may follow each other.
- **A reason is required** (≤ 1000 characters). It is stored on the refund (`payment.reason`), written to
  the audit log and shown in the payment details. It is not shown to the organization.
- **The refund is a payment row**: `kind = 'refund'`, a **negative** `amount_minor` in the payment's
  currency, the same quote, provider and subscription, `refund_of` = the refunded payment, `created_by` =
  the superadmin. So the "Paid: …" summary (succeeded payments, refunds negative) is net of refunds, and
  the CSV export carries `refund_of`, `refund_reason` and `refunded_minor`.
- **Money only, or refund and cancel.** Without the option only money moves: the subscription and the plan
  stay. With **"also cancel the subscription now"** the organization's subscription ends **now** — the
  same path as a final failed renewal (`end`: status `canceled`, the organization on the Free plan,
  entitlements follow at once, data kept). A cancel request for an organization without an active or
  past-due subscription is refused (400) before any money moves.
- **Order and locking.** In one transaction the refunded payment is locked (`FOR UPDATE`), the amount is
  checked and a `pending` refund row is inserted — it holds the amount, so concurrent refunds can't exceed
  the payment. The provider is then called outside the transaction (`Provider.Refund`, through the provider
  the payment was made with, which must be the active one), and a second transaction marks the row
  `succeeded` (and, with the option, ends the subscription) or `failed` with the provider's message (a
  failed refund holds nothing). Both outcomes are audited as `billing.payment_refunded` (a failure with
  result `failure`).
- **Idempotent.** The request carries an idempotency key (`idempotencyKey` in the body or the
  `Idempotency-Key` header, ≤ 64 characters); it is stored as `payment.idempotency_key` =
  `refund:<payment id>:<key>`. The same key for the same payment returns the first refund with
  `replayed: true` and moves no money. The web dialog makes one key per attempt (a new one after an error),
  so a double click never refunds twice. Without a key there is no protection across requests.
- **Referral bonus.** In the same transaction that marks the refund `succeeded`, `referral.OnRefundedTx`
  adjusts a Referral bonus that the refunded payment funds (only the organization's latest succeeded
  subscription payment counts): fully refunded or below the referral minimum → a held referral doesn't
  qualify, an active one is revoked; partially refunded → the bonus is recomputed from what is left. See
  `REFERRALS.md`, "Refunds". A failed or replayed refund changes nothing.
- **Notifications:** none yet. The notification service has no billing event types and billing sends no
  emails (renewal failures don't either); a "payment refunded" email to the organization's admins belongs
  with those (not built).

API:

- `POST /admin/payments/:id/refunds` `{amount?, reason, cancel?, idempotencyKey?}` — `amount` in minor units
  (omitted = everything left). Answers `{refund, payment, subscription, canceled, replayed}`: the refund
  row, the refunded payment with its new `refundedMinor` / `refundableMinor`, and the organization's
  subscription afterwards. 400: no reason, amount ≤ 0 or over what is left, a payment that can't be
  refunded, cancel without a live subscription; 402: the provider refused (the failed row is kept); 403:
  not a superadmin; 404: no such payment.
- `GET /admin/payments` rows carry `refundOf`, `reason`, `refundedMinor`, `refundableMinor` and
  `minorDigits` (the currency's decimals, `payment.MinorDigits`); `?refundOf=<payment id>` lists a payment's
  refunds.
- `GET /billing/payments` (the organization's own history on `/plan`) carries `refundOf` and
  `refundedMinor`, not the reason.

UI: in a payment's details on the Payments screen, **Refund…** (only while something is refundable) opens a
dialog: full (the rest, after earlier partial refunds) or partial amount in major units with the
currency's decimals, the reason, and "Also cancel the subscription now" with a warning that the
subscription ends immediately and the organization moves to Free. The table marks payments **Refunded** /
**Partially refunded**; the details show the refunded amount and every linked refund (date, amount,
status, who, reason), and a refund's details show the payment it refunds. The organization's `/plan`
payment history lists refunds (negative amounts) and marks refunded payments.

With the fake provider: buy a plan, open *Organizations → 💳 Payments*, open the payment and refund it.

## Fixed-term subscriptions

A subscription normally renews until it is cancelled. A **fixed term** makes it stop by itself: "$10/month ×
12 months" charges 12 payments and then ends at the end of the 12th period; the organization moves to Free (or
a configured free follow-up plan). Uses: a deal with a set end (a sponsored year), "first 12 months at $X"
offers, prepaid packages. An annual plan is a different thing (charged yearly, renews for ever); a term is N
payments of the subscription's own period, so it can be counted in months or in years.

### Storage

Migration `0055_fixed_term.sql` adds three columns to `subscription`:

| Column | Meaning |
|--------|---------|
| `periods_billed` | Which payment the current period is: 1 for a new subscription, +1 on every successful renewal (also a renewal that costs 0). Always counted, term or not. Subscriptions older than 0055 started at 1; `0056_periods_billed_backfill.sql` sets open-ended live ones to 1 + their succeeded renewal payments since their latest first payment (approximate: a renewal that cost 0 has no payment row, so the count may be low; the term editor's "current payment" stays editable). |
| `term_periods` | NULL = open-ended (renews until cancelled). N = N payments, then it ends. |
| `term_then_plan` | The plan after the term; NULL = Free. Must be a free plan (see below). |

**Why a count and not an `ends_at` date.** Renewals are period-aligned: each one moves the period by
`Period.AddTo` from the previous renewal date. A count is exactly "N payments" — no partial last period, no
question of what happens when an end date falls inside a period — and the end date is derived with the same
arithmetic the renewals use (`termEndsAt` = `period_end` + (N − `periods_billed`) periods), so the shown date
is the date the loop will stop. The price of a count is that the period must not change during a term; that
is enforced (below). Dates follow the UTC calendar (see *Renewal and failed payments*).

### Renewal

At a renewal date the loop first checks the term: when `periods_billed >= term_periods` it **doesn't charge**;
it ends the subscription (`status = canceled`, the same path as a cancellation) and moves the organization to
`term_then_plan` (or Free), recording `plan.changed` (reason "fixed term ended") and
`subscription.term_ended`. Otherwise it renews as usual and `periods_billed` goes up by one.

- **Retries / past due** work as before inside a term: a failed payment doesn't count; when a retry succeeds the
  count goes up. If a superadmin shortens the term while a payment beyond the new end is being retried, the
  next retry ends the subscription instead of charging.
- **Idempotent**: ending happens once (the subscription is no longer due); a renewal is counted only when its
  payment succeeds (`HandleEvent` ignores a payment that is no longer pending). A pending payment's result that
  arrives after the term ended doesn't renew or reopen the subscription; a success is flagged for a refund
  (see *Late payment results*).
- A customer's **cancellation** wins over the term: the subscription ends at the current period end (past due:
  at the next retry, without charging) and the organization goes to Free, also when a follow-up plan is set.

### Follow-up plan

Only a **free** plan (plan 0, or a plan whose price in the subscription's currency and period is 0) can follow
a term; it is checked when the term is set and again when it ends (if it has become paid since, the
organization goes to Free instead). A paid follow-up would mean charging the saved payment method for
something the customer never confirmed; that needs a customer-side confirmation flow (a "continue on Pro
after the term" choice at checkout or on `/plan`), which is the next step together with terms offered at
checkout. Until then a customer who wants to continue checks out again after the term (a new first payment).

### Changes during a term

- **Upgrade / downgrade** of the plan (same period): as today (upgrade now with proration, downgrade at the
  renewal). The count and the **end date stay the same**.
- **Monthly ↔ annual**: refused while a term runs (409 "the billing period can't change during the term");
  a superadmin can remove the term first. A term can't be set while a change of period is scheduled.
- **Customer cancel**: `cancel_at_end` as today (ends earlier than the term).
- **Superadmin**: set, extend, shorten (not below the current payment), change the follow-up plan, or remove the
  term (open-ended again). Each is audited: `subscription.term_set`, `subscription.term_changed`,
  `subscription.term_removed` (before / after of `termPeriods`, `periodsBilled`, `thenPlan`, `endsAt`).
- A new first checkout after the subscription ended starts open-ended at payment 1.

### API

- `PUT /admin/organizations/:id/subscription/term` (superadmin) — `{termPeriods, periodsBilled?, thenPlan?}`.
  `termPeriods` 1..1200 counts the payments already made; `periodsBilled` says which payment the current
  period is (omit to keep the count, e.g. to restart a "12 months from now" deal set it to 1); `thenPlan`
  null/0 = Free. Answers `{subscription}` like `GET /admin/organizations/:id/subscription`. 404 without a live
  subscription, 400 for a bad count or a paid follow-up, 409 when a change of period is scheduled.
- `DELETE /admin/organizations/:id/subscription/term` (superadmin) — remove the term.
- The subscription (customer `GET /billing/subscription`, superadmin views) carries `periodsBilled`,
  `termPeriods`, `termThenPlan`, `termThenPlanName` and `termEndsAt`.

### UI

- `/plan`: "Payment 3 of 12 · ends on <date>" (+ "then <plan>") instead of "Renews on".
- The Payments screen's subscription card (`/admin/payments?org=<id>`): the same line, and a **Fixed term**
  editor (number of payments, current payment, follow-up plan; Save / Remove term).

To try it with the fake provider: buy a monthly plan on `/plan`, open *Organizations → 💳 Payments* for
that organization, set a term of 3 payments, then press "Renew now (test)" on `/plan` (as a
superadmin) twice: "Payment 3 of 3"; the third press ends the subscription and the organization is on Free,
with no third renewal payment.

Not built yet: terms offered **at checkout** (a plan/price option "N payments", e.g. a promotion) — it needs a
term on the quote, the catalog and the plan cards; a **reminder** to the organization's admins some days
before a term ends — the notification service delivers only to the organization's own webhooks/chat
channels and the mailer has no admin-notification mail yet (it fits the planned in-app inbox / email
notifications); a paid follow-up plan with customer confirmation.

# PayPal payment provider

Package `shared/payment/paypal` implements `payment.Provider` (see `docs/BILLING.md`, "Payment
providers") with the PayPal REST API: **Orders v2** plus the **PayPal Vault** (saved PayPal accounts).
lnk.by still owns subscriptions, prices, renewal dates and proration. PayPal only takes money.

Status: written and unit-tested against an emulated PayPal API. **Not yet run against the PayPal
sandbox.** See [What still needs a sandbox](#what-still-needs-a-sandbox-todosandbox).

## What it does

| Provider method | PayPal call | Notes |
|---|---|---|
| `StartCheckout` | `POST /v2/checkout/orders` (intent `CAPTURE`) | `payment_source.paypal.attributes.vault` = `store_in_vault: ON_SUCCESS`, `usage_type: MERCHANT`, `customer_type: CONSUMER`, `usage_pattern: UNSCHEDULED_PREPAID`; `experience_context` = brand name, `user_action: PAY_NOW`, `shipping_preference: NO_SHIPPING`, `payment_method_preference: IMMEDIATE_PAYMENT_REQUIRED` (no eCheck), return/cancel URLs. Returns the `payer-action` link (or `approve`) as the checkout URL. `PayPal-Request-Id: checkout-<payment id>`. |
| (webhook `CHECKOUT.ORDER.APPROVED`) | `POST /v2/checkout/orders/{id}/capture` | The capture happens **inside `ParseWebhook`** (see below). `PayPal-Request-Id: capture-<order id>`. |
| `Charge` | `POST /v2/checkout/orders` with `payment_source.paypal.vault_id` | Merchant-initiated: `stored_credential` = `payment_initiator: MERCHANT`, `usage: SUBSEQUENT`, `usage_pattern: UNSCHEDULED_PREPAID`. PayPal creates and captures the order in one call. `PayPal-Request-Id` = the charge's `IdempotencyKey`. |
| `Refund` | `POST /v2/payments/captures/{capture_id}/refund` | Partial refunds allowed. `PayPal-Request-Id` = the refund's `IdempotencyKey`. The superadmin's reason is internal, so no `note_to_payer` is sent. |
| `ParseWebhook` | `POST /v1/notifications/verify-webhook-signature` | Then translates the event (table below). |

Every order and refund carries our id in `custom_id`:

- `co:<payment id>`: a checkout (first payment)
- `ch:<payment id>`: a renewal or upgrade charge
- `rf:<refund id>`: a refund made by lnk.by

Orders also set `invoice_id` = our payment id. PayPal shows it to the payer and, by default, requires it
to be unique per merchant account.

The OAuth2 client-credentials token (`POST /v1/oauth2/token`) is cached until shortly before it expires.
After a 401, the call is retried once with a new token.

### The flow

1. The customer picks a plan. Billing calls `StartCheckout` → PayPal order → the customer is redirected
   to PayPal, logs in and clicks **Pay Now**. PayPal sends them back to `SuccessURL` with
   `?token=<order id>&PayerID=...`. The page shows "payment pending" until the webhook lands.
2. PayPal sends **`CHECKOUT.ORDER.APPROVED`**. `ParseWebhook` verifies it, sees `co:` and captures the
   order. The capture response holds the capture id and the saved account
   (`payment_source.paypal.attributes.vault.id`, status `VAULTED`). It returns `checkout.succeeded`.
   Billing activates the subscription and stores the provider ref (see "Provider refs").
3. PayPal then sends **`PAYMENT.CAPTURE.COMPLETED`** for the same capture. `ParseWebhook` reads the order
   for the vault id and returns `checkout.succeeded` again. Billing ignores it because the payment is no
   longer pending. The same path covers a capture that was pending at step 2, and an APPROVED delivery
   that was lost.
4. At renewal or upgrade, billing calls `Charge` with the vault id. The result comes back immediately
   (`COMPLETED` → succeeded, `PENDING` → pending, `DECLINED`/`FAILED` or a 422 → failed). For a pending
   charge, `PAYMENT.CAPTURE.COMPLETED`/`DECLINED` with `ch:` reports the outcome later.

**Why capture inside the webhook.** Billing learns about checkout results only from webhooks, and the
return page is a static frontend route that doesn't call the server. Capturing in `ParseWebhook` keeps
the whole flow server-side and needs no new endpoint. A failed capture (outage) returns an error, so the
HTTP handler answers 400 and PayPal redelivers the notification later. Capturing twice is safe: the
request id makes PayPal replay the first capture, and `ORDER_ALREADY_CAPTURED` is handled by reading the
order.

### Webhook events

| PayPal event | `custom_id` | Event returned |
|---|---|---|
| `CHECKOUT.ORDER.APPROVED` | `co:` | capture → `checkout.succeeded` / `checkout.failed`; capture pending → `ErrIgnored` |
| `PAYMENT.CAPTURE.COMPLETED` | `co:` | `checkout.succeeded` (vault id read from the order) |
| `PAYMENT.CAPTURE.COMPLETED` | `ch:` | `payment.succeeded` |
| `PAYMENT.CAPTURE.DECLINED` / `PAYMENT.CAPTURE.DENIED` | `co:` / `ch:` | `checkout.failed` / `payment.failed` |
| `PAYMENT.CAPTURE.REFUNDED` | `rf:` | `refund.succeeded` (`PaymentID` = our refund id) |
| `PAYMENT.CAPTURE.PENDING`, any other type, no or foreign `custom_id` | | `ErrIgnored` |

### Provider refs

A checkout payment needs two PayPal ids: the **vault id**, used by later charges (the subscription's
`provider_ref`), and the **capture id**, used by refunds (the payment's `provider_ref`). Billing stores
the single `Event.ProviderRef` of `checkout.succeeded` in **both** places. So that ref is composite:

```
vault:<vault id>|capture:<capture id>      (capture:<capture id> when PayPal saved no account)
```

`Charge` reads the vault part and `Refund` reads the capture part. Renewal and upgrade payments store the
bare capture id (from `Result.ProviderRef` / `payment.succeeded`).

### Currencies

PayPal's list (https://developer.paypal.com/reference/currency-codes/): AUD BRL CAD CNY CZK DKK EUR HKD HUF
**ILS** JPY MYR MXN TWD NZD NOK PHP PLN GBP SGD SEK CHF THB USD. Any other currency is rejected before
PayPal is called. Amounts are sent as decimal strings. PayPal has **no decimals for HUF, JPY and TWD**,
and HUF and TWD do have decimals in ISO 4217. So an HUF/TWD amount must be whole units (15.00 HUF is sent
as `"15"`; 15.50 HUF is an error). BRL, CNY and MYR work only for in-country PayPal accounts.

## Environment

| Variable | Required | Meaning |
|---|---|---|
| `PAYMENT_PROVIDER=paypal` | yes | selects the provider |
| `PAYPAL_CLIENT_ID` | yes | REST app client id |
| `PAYPAL_CLIENT_SECRET` | yes | REST app secret (a secret: keep it out of git and logs) |
| `PAYPAL_WEBHOOK_ID` | yes | id of the webhook created for this app (used to verify notifications) |
| `PAYPAL_ENVIRONMENT` | no | `sandbox` (default) or `live`. Sandbox makes `Test()` true, so the UI shows "Test payments" and the provider refuses to start with `BILLING_LIVE=true`. |
| `PAYPAL_BRAND_NAME` | no | name on PayPal's pages (default `lnk.by`) |
| `PAYPAL_API_BASE` | no | overrides `https://api-m.sandbox.paypal.com` / `https://api-m.paypal.com` (tests) |

Without the client id, secret or webhook id, the factory returns `paypal.ErrNotConfigured`.

## Setup (sandbox)

1. **Developer account.** Log in at https://developer.paypal.com with a PayPal business account (or
   create one), then open **Apps & Credentials** with the **Sandbox** toggle on.
2. **Sandbox accounts.** Under **Testing Tools → Sandbox Accounts**, PayPal creates a default *Business*
   (merchant) and *Personal* (buyer) account. You can create more, for example a Personal account in
   Israel. Use **View/Edit account** to see the buyer's email and password for logging in at checkout.
3. **REST app.** **Apps & Credentials → Create App** (type *Merchant*), linked to the sandbox Business
   account. Copy the **Client ID** into `PAYPAL_CLIENT_ID` and the **Secret** into
   `PAYPAL_CLIENT_SECRET`.
4. **Features to check on the app** (app page → *Features*):
   - **Vault / "Save payment methods"**: must be enabled, or the `attributes.vault` instruction is
     refused or ignored.
   - **Accept payments**: on (default).
   - Reference transactions / billing agreements: PayPal says live merchant-initiated charges of a saved
     PayPal account require the account to be *approved and configured for billing agreements*
     (https://developer.paypal.com/docs/checkout/save-payment-methods/purchase-later/payment-tokens-api/paypal/).
     Sandbox usually allows it. For live, ask PayPal (business support / account manager) to enable
     **Vault with reference transactions** for the live account **before going live**.
5. **Webhook.** On the app page, **Add Webhook**. Use the URL `<API base>/billing/webhook/paypal` (for
   example `https://api.lnk.by/billing/webhook/paypal`). It must be public HTTPS; for a local server, use
   a tunnel such as `cloudflared` or `ngrok`. Subscribe to:
   - `Checkout order approved` (`CHECKOUT.ORDER.APPROVED`)
   - `Payment capture completed` (`PAYMENT.CAPTURE.COMPLETED`)
   - `Payment capture declined` (`PAYMENT.CAPTURE.DECLINED`)
   - `Payment capture denied` (`PAYMENT.CAPTURE.DENIED`), if listed (PayPal files it under Payments v1)
   - `Payment capture pending` (`PAYMENT.CAPTURE.PENDING`), optional (ignored)
   - `Payment capture refunded` (`PAYMENT.CAPTURE.REFUNDED`)

   Copy the **Webhook ID** into `PAYPAL_WEBHOOK_ID`.
6. Set `PAYMENT_PROVIDER=paypal`, `PAYPAL_ENVIRONMENT=sandbox`, and restart the server.
7. **Live** later: repeat steps 3–5 with the toggle on **Live** (new client id, secret and webhook id),
   set `PAYPAL_ENVIRONMENT=live` and `BILLING_LIVE=true`.

## Testing end to end (sandbox)

1. Buy a plan in an organization (choose USD or ILS). You are redirected to `sandbox.paypal.com`; log in
   as the sandbox Personal account and click **Pay Now**.
2. In the server log, `POST /billing/webhook/paypal` arrives (APPROVED, then CAPTURE.COMPLETED). The
   payment becomes *succeeded*, the plan is applied, and in *Organizations → 💳 Payments* the payment's
   provider ref looks like `vault:…|capture:…`.
3. Under **Testing Tools → Webhooks Events** (or the app's webhook page) you can see the deliveries and
   resend one. A resend must not double-apply anything.
4. **Renewal / upgrade:** upgrade the plan (proration charge), or move a subscription's renewal date into
   the past and run the renewal job. The charge should be *succeeded* immediately with a bare capture id.
5. **Refund:** refund the first payment fully, then a renewal partially. Check the sandbox Business
   account's activity (https://www.sandbox.paypal.com) for the refunds.
6. **Declines:** PayPal's sandbox *negative testing* (enable it on the sandbox Business account's
   settings, then use special amounts / the `PayPal-Mock-Response` header) simulates
   `INSTRUMENT_DECLINED` etc. Also try cancelling the saved agreement from the buyer account
   (sandbox.paypal.com → Settings → Payments → Manage automatic payments), then renew: it should fail with
   a readable message.
7. **Signature:** POST any JSON to the webhook URL with curl. It must be rejected with 400.

## What still needs a sandbox (`TODO(sandbox)`)

- The checkout create response's approval link rel: `payer-action` (expected with `payment_source.paypal`)
  or `approve`. Both are accepted.
- Whether a capture response can carry vault status `APPROVED` (vaulting still in progress) instead of
  `VAULTED`. Today such an id is not stored and renewals would fail with "no saved PayPal account". If
  it happens, also subscribe to `VAULT.PAYMENT-TOKEN.CREATED`.
- Whether the `PAYMENT.CAPTURE.COMPLETED` resource carries `supplementary_data.related_ids.order_id`
  (needed to read the vault id for a checkout capture).
- Whether the `PAYMENT.CAPTURE.REFUNDED` resource is the refund (with our `custom_id`) or the capture.
- Whether `usage_pattern: UNSCHEDULED_PREPAID` (vault and `stored_credential`) is accepted and right for
  the account. The alternative is `SUBSCRIPTION_PREPAID`, but amounts change with prices and proration.
- Whether `stored_credential` on a vault-id charge is accepted as sent (the PayPal sample omits it; the
  schema allows it).
- `PAYMENT.REFUND.FAILED` for a refund that was `PENDING` is not handled: billing keeps it succeeded.
- `invoice_id` uniqueness: confirm a declined capture doesn't "use up" the invoice id. That is fine
  today, because each attempt is a new payment row.

## Limits and risks

- **Live merchant-initiated charges need PayPal approval** (billing agreements / reference transactions).
  Without it, renewals and upgrades fail with a PayPal issue code. Ask PayPal early.
- **Customers can cancel the saved agreement** in their PayPal account at any time. The next renewal then
  fails (`AGREEMENT_ALREADY_CANCELLED` or similar) and billing's normal retry → Free path follows. There
  is no "update payment method" flow yet: the customer has to buy again through checkout.
- **Fees**: PayPal charges per transaction, plus currency conversion and cross-border fees. Refunds
  return the payment but PayPal may keep the fixed fee.
- **Holds and pending funds**: a new merchant account can have funds held (`PENDING` with
  `PENDING_REVIEW` / `RECEIVING_PREFERENCE_MANDATES_MANUAL_ACTION`, for example receiving a currency the
  account doesn't hold yet). Such captures are reported later by webhook. Check *Payment receiving
  preferences* so ILS/USD/EUR are accepted automatically.
- **Disputes and chargebacks** (`PAYMENT.CAPTURE.REVERSED`, `CUSTOMER.DISPUTE.*`) are not handled.
- **Refunds made in PayPal's dashboard** are ignored, because lnk.by has no refund row for them. Refund
  through lnk.by instead.
- **Card payments** through PayPal (advanced card fields) are out of scope. Customers pay with a PayPal
  account (including a card added to it).
- **Risk data**: PayPal recommends FraudNet/Magnes risk data (`PayPal-Client-Metadata-Id`) for
  *customer-present* vaulted payments. lnk.by's vaulted payments are merchant-initiated, so it is not
  sent.

## Notes for the integrator

- **Import the package** so its `init()` registers `paypal`, for example
  `import _ "github.com/lnk.by/shared/payment/paypal"` in the server and lambda mains.
- **`paypal.ErrIgnored`**: `ParseWebhook` returns it (wrapped) for a correctly signed notification with
  nothing to report. The webhook handler currently answers 400 to any error, which makes PayPal retry for
  days and eventually mark the webhook as failing. Map `errors.Is(err, paypal.ErrIgnored)` (or a shared
  sentinel) to **200**.
- **`paypal.ErrNotConfigured`** should be mapped to the shared "not configured" sentinel.
- **Composite provider ref** (above). If `payment.Event` gains a separate payment ref (capture id) next to
  the saved-method ref, the adapter can drop the composite. `parseRef` already accepts bare ids.
- **Charge errors**: a network error or a PayPal 5xx is returned as an error. Billing treats it as a
  failed renewal, but PayPal may still have charged. The next retry uses a new idempotency key (the
  attempt number is in it), so a double charge is possible in that rare case. A safer core would keep the
  same key for a retry after an *error* (as opposed to a decline), or query by key before retrying.
- `refund.succeeded` from the webhook carries **our refund id** as `PaymentID`. That row is already
  finalized by the synchronous `Refund` call, so `HandleEvent` ignores it.

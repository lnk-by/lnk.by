# Israeli payment providers: Cardcom and Tranzila

Two adapters of `payment.Provider` (see [BILLING.md](../BILLING.md), "Payment providers"), for customers
paying with Israeli cards in shekels:

| | Cardcom | Tranzila |
|---|---|---|
| `PAYMENT_PROVIDER` | `cardcom` | `tranzila` |
| Package | `shared/payment/cardcom` | `shared/payment/tranzila` |
| API | v11 JSON, [OpenAPI](https://secure.cardcom.solutions/swagger/v11/swagger.json) ([rendered](https://secure.cardcom.solutions/Api/v11/Docs)) | [docs.tranzila.com](https://docs.tranzila.com): payment page + API v1/v2 |
| Payment page | Low Profile page (`LowProfile/Create`) | hosted page `direct.tranzila.com/<terminal>/iframenew.php` |
| Webhook | `WebHookUrl`, JSON, **not signed** | notify URL, form fields, **not signed** |
| How a webhook is verified | `LowProfile/GetLpResult` with the call's LowProfileId | `POST /v1/transactions` with the call's transaction index + a signed reference |
| Saved card | token + expiry (`ChargeAndCreateToken`) | token + expiry (`tranmode=AK`) |
| Idempotent charge | `ExternalUniqTranId` (documented, returns the first transaction) | `DCdisable` (terminal field 20, 24 hours back) |
| Refund | `Transactions/RefundByTransactionId` (needs the API password) | credit transaction (`txn_type: credit`) |
| Currencies | ILS, USD, EUR | ILS, USD, EUR |
| Tax documents | built in (`CARDCOM_DOCUMENTS=true`) | invoice module (paid add-on), not driven by the adapter |

Both only take money. lnk.by keeps the subscription, the price, renewal dates and proration, and charges the
saved card itself for renewals and upgrades. Neither provider's own recurring billing ("הוראת קבע" /
standing orders) is used.

## The flow

1. **Checkout** (`StartCheckout`): lnk.by creates a `pending` payment and gets a page URL from the provider.
   The customer pays there. The page charges the first amount **and saves a card token**.
2. **Webhook** (`POST <API base>/billing/webhook/cardcom` or `/tranzila`): the provider reports the deal.
   The call is not signed, so the adapter never trusts its content. It takes one id from the call, asks the
   provider's API about it, and builds the event from that answer only. A successful first payment becomes
   `checkout.succeeded` for our payment id, with `ProviderRef` = the saved card (below).
3. **Renewals and upgrades** (`Charge`): lnk.by charges the saved token with no customer present. Each
   charge carries the idempotency key, so a retry never charges twice.
4. **Refunds** (`Refund`): a superadmin refunds all or part of a payment (BILLING.md, "Refunds").

### The provider reference

The adapters keep everything a later call needs in the one `provider_ref` string, as a URL query string:

| key | Cardcom | Tranzila |
|---|---|---|
| `t` | token (`TokenInfo.Token`) | token (`credit_card_token`, the page's `TranzilaTK`) |
| `e` | card expiry `MMYY` | card expiry `MMYY` |
| `x` | `TranzactionId` | transaction index |
| `a` | — | authorization number (a Tranzila credit needs it) |
| `n` | — | terminal of the transaction |

`checkout.succeeded` carries the token, the expiry and the first transaction. Billing stores this string
on the subscription (where `Charge` reads it) and on the first payment (where `Refund` reads it). A Cardcom
charge's reference is only `x=<id>`. A Tranzila charge's reference repeats the card, because a Tranzila
credit needs the card again. A token can't charge anything without our API credentials. It is still never
logged and never put into an error message, and nor is any other card data.

### Cardcom specifics

- `LowProfile/Create`: `Operation=ChargeAndCreateToken`, `ReturnValue` = our payment id, `ISOCoinId`
  (1 = ILS, 2 = USD, 978 = EUR), `Language` `he` for Israeli customers (or `CARDCOM_LANGUAGE`), else `en`,
  the customer's email pre-filled, and `SuccessRedirectUrl` / `FailedRedirectUrl` + `CancelRedirectUrl` =
  lnk.by's success and cancel pages. The amount is set on the server, so the customer can't change it.
- Webhook: Cardcom POSTs the `LowProfileResult` (JSON) to `WebHookUrl`. The adapter reads only
  `LowProfileId` (also accepted from a form field or a `lowprofilecode` query parameter) and calls
  `GetLpResult`. It then checks that the answer is for our terminal, that its `ReturnValue` is a payment id,
  and that the payment id doesn't contradict the call's own claim. It maps the answer like this:
  - deal and transaction approved, with a token → `checkout.succeeded`;
  - codes 5117/5118/5119 (the deal is still open on the page, and the customer may retry) → `ErrIgnored`;
  - any other code from a finished deal → `checkout.failed` with Cardcom's description (long digit runs
    removed);
  - approved but **no token** → an error, not a failure, because money was taken. Check that tokens are
    enabled on the terminal.
- Charge: `Transactions/Transaction` with `Token`, `CardExpirationMMYY`, `ExternalUniqTranId` = the
  idempotency key (keys over 50 characters are replaced by a stable hash), and
  `ExternalUniqUniqTranIdResponse=true`. With that flag a repeated id returns the first transaction instead of
  error 608. After a network error, a 5xx, or a 608, the adapter asks
  `Transactions/GetTransactionByExternalUniqTran` whether the charge exists. If it does, the adapter returns
  that charge.
- Refund: `Transactions/RefundByTransactionId` with `PartialSum` = the amount, `AllowMultipleRefunds=true`
  (so several partial refunds can follow each other), and `ExternalRefundDealId` = the idempotency key.

### Tranzila specifics

- Page URL: `<TRANZILA_DIRECT_BASE>/<TRANZILA_TERMINAL>/iframenew.php?sum=…&currency=…&tranmode=AK&cred_type=1&DCdisable=…&success_url_address=…&fail_url_address=…&notify_url_address=…&email=…&pdesc=…&lang=…`.
  - `currency`: 1 = ILS, 2 = USD, 978 = EUR. `lang=il` for Israeli customers (or `TRANZILA_LANG`).
  - `tranmode=AK`: charge and create a token ("With token add K (AK, NK, VK)").
  - `DCdisable` = `lnk1.<payment id>.<amount minor>.<currency>.<signature>`. The signature is an HMAC with
    `TRANZILA_SECRET`. The value is unique per payment, so Tranzila won't take the same checkout twice. Tranzila
    stores it in terminal field 20, and the lookup returns it as `user_defined_20`.
  - With `TRANZILA_HANDSHAKE=true`, the adapter first calls `POST /v2/handshake/create`, and the page also gets
    `thtk`. Tranzila then rejects a page whose sum was edited (error 912791).
- Notify: the adapter reads only `index` (or `transaction_id`) from the form or query string and looks the
  transaction up (`POST /v1/transactions`, `transaction_index`). From the record it:
  1. reads `user_defined_20` and checks the signature, which gives the payment id, amount and currency;
  2. rejects the call when its own `DCdisable` differs from the record's;
  3. maps a declined attempt (`processor_response_code` ≠ `000`) → `ErrIgnored`, because the customer can try
     another card on the same page;
  4. checks that the record's amount and currency equal the signed ones. A mismatch is an error that says
     "refund it in my.tranzila". The customer may have edited the GET URL, which can't happen with the
     handshake on;
  5. requires a token and an expiry, then returns `checkout.succeeded`.
- Charge: `POST /v1/transaction/credit_card/create`, `txn_type: debit`, on `TRANZILA_TOKEN_TERMINAL`.
  `card_number` = the token (the documented way to charge a token), with `expire_month`, `expire_year`, and
  one item at the gross price (`price_type: G`, VAT included). `user_defined_fields: [{name: DCdisable,
  value: lnk.c.<key>}]` makes a repeated key a refused duplicate. After a network error, a 5xx, or the
  duplicate answer ("This payment has already been made…"), the adapter searches yesterday's and today's
  transactions for that `DCdisable` and returns the match.
- Refund: the same endpoint, `txn_type: credit`, with `reference_txn_id`, `authorization_number`, the token and
  expiry, on the original transaction's terminal. `DCdisable = lnk.r.<key>`.
- API authentication, on every call: `X-tranzila-api-app-key`, `X-tranzila-api-request-time` (Unix
  seconds), `X-tranzila-api-nonce` (80 hex characters), and `X-tranzila-api-access-token` =
  hex(HMAC-SHA256(key = secret + time + nonce, message = app key)), as on
  [Authentication](https://docs.tranzila.com/docs/payments-and-billing/authentication).

## Environment

### Cardcom

| Variable | | |
|---|---|---|
| `PAYMENT_PROVIDER` | `cardcom` | |
| `CARDCOM_TERMINAL` | required | terminal number (מספר מסוף) |
| `CARDCOM_API_NAME` | required | API user name ("ApiName", שם משתמש API) |
| `CARDCOM_WEBHOOK_URL` | optional | overrides the webhook URL billing computes (`API_BASE_URL` + `/billing/webhook/cardcom`) |
| `CARDCOM_API_PASSWORD` | for refunds | API password ("ApiPassword"). Without it, every refund fails with a clear message |
| `CARDCOM_DOCUMENTS` | optional | `true`: Cardcom issues the tax document for each charge (below) |
| `CARDCOM_LANGUAGE` | optional | page language `he` / `en` / `ru` / `sp`. Default: `he` for IL customers, else `en` |
| `CARDCOM_TEST` | optional | `true`: show the "Test payments" badge. Implied by the public test terminal `1000` |
| `CARDCOM_API_BASE` | tests | default `https://secure.cardcom.solutions` |

### Tranzila

| Variable | | |
|---|---|---|
| `PAYMENT_PROVIDER` | `tranzila` | |
| `TRANZILA_TERMINAL` | required | the payment page terminal name (שם מסוף) |
| `TRANZILA_APP_KEY` | required | API public key |
| `TRANZILA_SECRET` | required | API secret key. Also signs the checkout reference |
| `TRANZILA_TOKEN_TERMINAL` | optional | the terminal for token charges, if Tranzila gave you a separate one (often `<name>tok`). Default `TRANZILA_TERMINAL` |
| `TRANZILA_NOTIFY_URL` | optional | overrides the notify URL billing computes (`API_BASE_URL` + `/billing/webhook/tranzila`), sent with each page |
| `TRANZILA_HANDSHAKE` | recommended | `true`: lock the page's amount with a handshake. Enable it on the terminal first |
| `TRANZILA_LANG` | optional | page language (`il`, `ru`, `es`, …). Default: `il` for IL customers, else English |
| `TRANZILA_TEST` | optional | `true` on a test terminal: "Test payments" badge, and a refusal to start when `BILLING_LIVE=true` |
| `TRANZILA_API_BASE`, `TRANZILA_DIRECT_BASE` | tests | default `https://api.tranzila.com`, `https://direct.tranzila.com` |

With none of the required variables set, the provider is simply not offered (`payment.ErrNotConfigured`).
With only some set, or an invalid terminal, the server refuses to start. A test terminal (Cardcom `1000`, `CARDCOM_TEST`, `TRANZILA_TEST`) refuses
to start when `BILLING_LIVE=true`, like the fake provider.

## Setup, step by step

### Cardcom

1. **Open an account and a terminal** with Cardcom (cardcom.solutions). Ask for:
   - a **terminal for internet transactions** (מסוף אינטרנטי) in ILS, plus USD/EUR if you want those;
   - the **token module** (טוקן / שמירת כרטיס), so that `ChargeAndCreateToken` and token charges work;
   - **API access**: the API user name (**ApiName**) and the **API password** (needed for refunds);
   - if Cardcom will issue your invoices: the **documents module** (מודול מסמכים), set to your business type
     (below).
2. Ask Cardcom for the **test credentials**: the public test terminal is `1000`, but ask them for its current
   ApiName and the **test card numbers**.
3. Set the environment (above). The webhook URL (`API_BASE_URL` + `/billing/webhook/cardcom`) must be reachable from the internet. For a local test,
   use a tunnel (for example `cloudflared tunnel --url http://localhost:8080`) and point the variable at
   `https://<tunnel>/billing/webhook/cardcom`.
4. In the Cardcom panel, check that the terminal allows **3-D Secure** as you want it. The adapter leaves
   3DS to the terminal's setting.

### Tranzila

1. **Open a terminal** with Tranzila (tranzila.com). Ask for:
   - the **payment page / iframe** (דף סליקה / iframe);
   - the **token module** (מודול טוקנים). It's needed for `tranmode=AK` and for the handshake;
   - a **token / charge terminal**, if they issue a separate one for token charges. Its name goes into
     `TRANZILA_TOKEN_TERMINAL`;
   - **API V2 access**: the app (public) key and the secret key;
   - the **invoice module**, if Tranzila will issue your invoices (below).
2. In **my.tranzila.com**:
   - *Settings → Terminal → Additional fields for transaction* (שדות נוספים לעסקה): define **field 20 as
     `DCdisable`** on every terminal you use (payment page and token, parent and child). **This is required.**
     The adapter finds its payment id in that field, and it is also the duplicate-charge guard. Without it,
     every notify fails verification.
   - *Settings → Terminal → iFrame → Advanced*: **Enable Hand Shake**, then set `TRANZILA_HANDSHAKE=true`.
     Once enabled, every page needs a `thtk`, so set both together.
   - *Payment page → Security*: set the **Notify URL** to `https://<API host>/billing/webhook/tranzila`, if you
     don't set `TRANZILA_NOTIFY_URL`. Keep the notify format as form fields. Set the return method to POST.
3. Ask Tranzila for a **test terminal** and **test card numbers**, and set `TRANZILA_TEST=true` while you
   use it.

## Testing end to end

With a test terminal:

1. Set the variables and `PAYMENT_PROVIDER`, and expose the API through a tunnel for the webhook.
2. On `/plan`, buy a plan. The page opens. Pay with a test card. lnk.by should switch the plan when the
   webhook arrives. The payment's `provider_ref` holds `t=…&e=…&x=…`.
3. **Decline**: pay with a declining test card. The page shows the error and the payment stays `pending`.
   Cardcom: the deal is still open. Tranzila: `ErrIgnored`. Close the page; billing's pending-checkout handling
   applies.
4. **Renewal**: let a renewal fall due (or move the subscription's period end in a test DB). The charge uses
   the token. Run it twice with the same key: the second run must return the first transaction
   (Cardcom: `ExternalUniqUniqTranIdResponse`; Tranzila: the `DCdisable` duplicate + the search).
5. **Upgrade**: upgrade the plan to charge the prorated amount.
6. **Refund**: in *Organizations → 💳 Payments*, refund part, then the rest. Check both in the provider's
   panel.
7. **Forged webhook**: POST a made-up LowProfileId or index to the webhook URL. The answer is 400 and
   nothing changes.

## Israeli tax documents (חשבונית מס / קבלה)

An Israeli business must issue a document for every payment it receives. An **עוסק פטור** (exempt dealer)
issues a **receipt** (קבלה). An **עוסק מורשה** (licensed dealer) issues a **tax invoice/receipt**
(חשבונית מס/קבלה) with VAT, and a **credit document** (חשבונית זיכוי) for refunds. Large B2B invoices also
need an **allocation number** (מספר הקצאה) from the Tax Authority under the invoices reform. The threshold is
being lowered in steps, so check the current one with your accountant.

- **Cardcom** has a documents module. With `CARDCOM_DOCUMENTS=true`, the adapter sends a `Document` with each
  checkout and each token charge: the customer's email (the document is emailed), and one product line with
  the description and the charged amount. Without `DocumentTypeToCreate`, Cardcom uses the terminal's
  configured type ("Auto"), for example `TaxInvoiceAndReceipt` or `Receipt`. **Refunds create no document**,
  because `RefundByTransactionId` has no document field. Issue the credit document in the Cardcom panel, or
  later through `Documents/CreateDocument` (follow-up).
- **Tranzila** issues documents only with its paid **invoice module**, configured on the terminal. The adapter
  sends `pdesc` (the description) on the page and one item on token charges. Whether the module issues a
  document for API token charges and for credits is not documented (TODO(sandbox)). Tranzila also has a
  separate [Invoices API](https://docs.tranzila.com/docs/invoices/invoices-api), which the adapter doesn't
  use.

**What you must decide (with your accountant):**

1. Exempt or licensed dealer, and so which document type.
2. Who issues documents: the provider's module (Cardcom documents / Tranzila invoices), a separate invoicing
   service (Green Invoice/Morning, iCount, …), or lnk.by itself (not built). Pick **one**, so that no payment
   gets two documents.
3. VAT on sales to customers abroad. Services exported to foreign residents may be zero-rated, which affects
   which prices include VAT (`PricesIncTax`). The adapters always charge the amount billing computed, as a
   gross (VAT-inclusive) amount.
4. The document language (Hebrew is the default) and who receives it (the customer's billing email).

## TODO(sandbox): check with a real test terminal

Cardcom:

- The **webhook body format**: the OpenAPI callback says JSON `LowProfileResult`. Form fields and
  `lowprofilecode` are accepted too.
- Which `GetLpResult` `ResponseCode`s besides 5117/5118/5119 mean an open deal, and whether Cardcom sends a
  webhook for a deal the customer abandons.
- The `TokenInfo.CardYear` format (2 or 4 digits). Both are handled.
- The maximum length of `ExternalUniqTranId`. Keys over 50 characters are hashed.
- That `ExternalUniqUniqTranIdResponse=true` returns the first transaction with `ResponseCode` 0, and what
  `GetTransactionByExternalUniqTran` answers when nothing matches.
- Whether `ExternalRefundDealId` de-duplicates refunds, and the exact result of a full refund sent as
  `PartialSum` = the whole amount.
- The public test terminal's current ApiName and test cards.
- The `Document` defaults when `CARDCOM_DOCUMENTS=true` (document type, VAT handling of `UnitCost`).

Tranzila:

- That `iframenew.php` accepts all parameters by **GET** in a top-level page. The docs prefer POST and say a
  redirect page takes POST only. If GET is refused, the integrator needs an auto-submitting POST page
  (`Checkout` has only a URL).
- That **`DCdisable` on the page** is stored as field 20 and returned by `/v1/transactions` as
  `user_defined_20`, and that its value may hold ~90 characters. If not, use another user-defined field.
- The notify field names (`index`, `transaction_id`, `Response`, `DCdisable` echoed). Whether a notify is sent
  for declined attempts.
- The `/v1/transactions` record formats: `currency` (code or ISO), `amount` (decimal string),
  `expiration_year` (2 or 4 digits), and whether `credit_card_token` is filled.
- The error code of the DCdisable duplicate answer (only its message text is documented), whether DCdisable
  applies to credits, and whether a token charge needs field 20 to be defined on the token terminal too.
- Whether a token charge on the **token terminal** must reference the payment page terminal's token, and
  whether a credit must run on the original terminal (the adapter uses the original terminal, `n`).
- `price_type: G` and the sum of `items` as the charged amount. The `unit_price` schema says integer, but the
  examples use decimals.
- Whether partial credits can repeat on one transaction (error 23002 "Already Credited this transaction id").
- The handshake response with `request_params`, and the 20-minute `thtk` lifetime against a slow customer.

## Limits and risks

- **Currencies**: ILS, USD and EUR. Any other currency is refused with a clear error. Tranzila's API lists
  more (GBP, CAD, …), but its page documents only ILS, USD, EUR and GBP, and Cardcom accepts any ISO code its
  terminal supports. Add more after checking the terminal.
- **Unsigned callbacks**: neither provider signs its webhook. Both adapters verify by asking the provider's
  API, and accept only what that answer says. So a webhook needs a working outbound call, and the adapter's
  `ParseWebhook` makes one.
- **Tranzila amount tampering**: the page URL is a GET with `sum=` in it. The signed reference catches an
  edited sum after the fact; the money was still taken, so the adapter's error asks for a refund by hand.
  `TRANZILA_HANDSHAKE=true` prevents it up front: use it.
- **Idempotency**:
  - Cardcom charges are idempotent by a documented field. Cardcom refunds and Tranzila refunds rely on
    billing's own idempotency (one pending refund row per key). The adapters never retry a refund
    automatically. A refund whose answer was lost (a timeout) is reported as failed, and must be checked in
    the panel before a second attempt.
  - Tranzila's duplicate guard looks back 24 hours, and the fallback search covers yesterday and today (UTC).
    A charge repeated after that, with the same key, is not caught.
  - A charge whose answer was lost, and which the lookup doesn't find, is reported as an error. Billing marks
    it failed, and the next retry uses a new key, so a charge that actually went through would be charged
    again. The lookup makes this unlikely, but check the panel after network incidents.
- **Declines on the page are not reported as `checkout.failed`**: the customer can retry on the same page, and
  a `checkout.failed` followed by a success would leave a paid payment marked failed. A page the customer
  abandons leaves the payment `pending`.
- **The token is in `provider_ref`**, so it appears in the superadmin payments CSV export. It can't be used
  without our API credentials, but consider masking it in exports.
- **Apple Pay / Google Pay / Bit** on the providers' pages save no token for later charges, so they don't fit
  subscriptions. The adapters don't enable them.

## Integration

Done:
- `server/main.go` and `aws/api/main.go` import both packages, so `cardcom` and `tranzila` are registered.
- The package `ErrIgnored` / `ErrNotConfigured` are the shared `payment.ErrIgnored` / `payment.ErrNotConfigured`:
  the webhook answers **200** to an ignored notification.
- The webhook / notify URL comes from `CheckoutRequest.WebhookURL` (billing: `API_BASE_URL` +
  `/billing/webhook/<name>`); `CARDCOM_WEBHOOK_URL` / `TRANZILA_NOTIFY_URL` only override it.
- Cardcom's checkout event reports the card as `ProviderRef` (kept on the subscription) and only the deal
  (`x=<id>`) as `PaymentRef`, so card tokens are not copied onto payment rows. Tranzila's refund needs the
  card again, so its payment rows keep the full ref; refs are masked in superadmin views and exports.
- Abandoned or declined pages: billing expires checkout payments still pending after 24 hours.

Remaining:
- The checkout language follows `Country` (IL → Hebrew); `CheckoutRequest.Language` is not used yet.
- Neither provider reports token charges or refunds later, so `Charge` never returns `pending`.

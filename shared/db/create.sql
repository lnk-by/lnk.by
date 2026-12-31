-- Billing catalog: one row per subscription tier — purely what the customer is CHARGED.
-- It holds no capabilities; those live in the `entitlement` tree (see docs/ENTITLEMENTS.md).
-- The link "tier N -> its default capability bundle" is the naming convention def:org:N /
-- def:usr:N in `entitlement`, not an FK here, so this table stays a pure billing object.
CREATE TABLE IF NOT EXISTS plan (
	plan        INT PRIMARY KEY,                 -- the plan's id: seeded 0–3, new plans from plan_id_seq (1000+); order is `sort`, not the id
	name        VARCHAR(64) NOT NULL,            -- display name, e.g. 'Free', 'Pro'
	price_cents INT NOT NULL DEFAULT 0,          -- DEPRECATED: prices live in plan_price (kept in sync for USD; dropped later)
	currency    VARCHAR(3) NOT NULL DEFAULT 'USD', -- DEPRECATED with price_cents
	created_at  TIMESTAMPTZ NOT NULL DEFAULT now(),
	updated_at  TIMESTAMPTZ NOT NULL DEFAULT now()
);

INSERT INTO plan (plan, name, price_cents) VALUES
	(0, 'Free',       0),
	(1, 'Starter',    900),
	(2, 'Pro',        2900),
	(3, 'Enterprise', 9900)
ON CONFLICT (plan) DO NOTHING;

-- Capability tree. One row = one bundle of (nullable) capabilities + a parent to inherit from;
-- NULL column = "ask my parent". Resolution walks parent_id to the root, first non-null wins.
-- Seed rows have readable PKs (the only code<->DB coupling): 'root' (absolute floor, every
-- column non-null so resolution always terminates), 'anonymous' (logged-out floor), and def:org:N /
-- def:usr:N (the default an org / independent user on plan N receives). Override rows (per org,
-- member or customer) get short random PKs and point their parent at the relevant default.
CREATE TABLE IF NOT EXISTS entitlement (
	id                    VARCHAR(32) PRIMARY KEY,
	parent_id             VARCHAR(32) REFERENCES entitlement(id) ON DELETE RESTRICT,
	max_short_urls        INT,      -- -1 = unlimited
	custom_keys           BOOLEAN,
	max_campaigns         INT,      -- -1 = unlimited
	max_urls_per_campaign INT,      -- -1 = unlimited
	max_ttl_seconds       INT,      -- 0 = unlimited
	stats_level           INT,      -- 0 none .. 3 hourly/geo
	smart_routing         BOOLEAN,
	max_seats             INT,      -- members per org; -1 = unlimited
	max_owned_organizations     INT,      -- orgs a user may create (resolved per-user); -1 = unlimited
	max_landing_pages     INT,      -- -1 = unlimited
	max_routers           INT,      -- -1 = unlimited
	max_brand_protections INT,      -- brand/short-code protections per org; -1 = unlimited
	custom_qr             BOOLEAN,  -- branded QR (logo/colours)
	form_relay            BOOLEAN,  -- server-side form forwarding to an external URL
	brand_protection      BOOLEAN,  -- may request brand/short-code protection
	max_blocked_attempts  INT,      -- flagged URL-creation attempts tolerated before auto-block; -1 = never
	max_qr_codes_per_link INT,      -- QR codes (each with its own ref) per short link; -1 = unlimited
	stats_history_days    INT,      -- days of click stats kept and shown; -1 = unlimited
	custom_qr_refs        BOOLEAN,  -- may choose a QR code's ref (?qr=<ref>) or derive it from the name; otherwise refs are qr, qr-2, …
	max_api_tokens        INT,      -- API tokens per organization; 0 = no API access, -1 = unlimited
	api_token_ttls        VARCHAR(128), -- lifetimes a new API token may get, comma-separated <n>h / <n>d / never; the first is the default
	qr_stats              BOOLEAN,  -- QR scans vs link clicks and scans per QR code (also below stats_level 3)
	preview_refresh_min_days INT,   -- fastest automatic link-preview refresh allowed, in days (lower = more); >= 1
	link_passwords        BOOLEAN,  -- may protect a short link with a password
	max_notification_subscriptions INT, -- notification subscriptions (webhooks, Slack, …) per organization; -1 = unlimited
	audit_days            INT,      -- days of audit log an org admin may view; 0 = no audit view, -1 = unlimited
	max_visitor_period_days INT,    -- longest visitor counting period, days: 1 day, 7 week, 31 month, 92 3 months, 366 year
	max_upload_mb         INT,      -- largest file a member may upload, MB (1..100)
	storage_mb            INT,      -- total size of an organization's stored uploads, MB; -1 = unlimited
	assistant_questions_monthly INT, -- AI assistant ("Ask lnk.by") questions per calendar month (UTC); 0 = not available, -1 = unlimited
	city_stats            BOOLEAN,  -- the Cities breakdown of click statistics (migration 0067)
	conversions_monthly   INT,      -- conversions (leads, sales, refunds) recorded per calendar month (UTC); 0 = not available, -1 = unlimited
	max_monitored_hosts   INT,      -- hosts the organization monitors with its own slots (docs/LINK_HEALTH.md); -1 = unlimited
	health_check_minutes  INT,      -- shortest health-check interval of its hosts, minutes (lower = more often); >= 1
	created_at            TIMESTAMPTZ NOT NULL DEFAULT now(),
	updated_at            TIMESTAMPTZ NOT NULL DEFAULT now()
);

-- Seed roots first (root has no parent and is fully populated), then the per-tier defaults.
-- def:org:N and def:usr:N carry identical values today but are separate rows so an org and a
-- solo user on the same tier can diverge later without a schema change.
INSERT INTO entitlement (id, parent_id, max_short_urls, custom_keys, max_campaigns, max_urls_per_campaign, max_ttl_seconds, stats_level, smart_routing, max_seats, max_owned_organizations, max_landing_pages, max_routers, max_brand_protections, custom_qr, form_relay, brand_protection, max_blocked_attempts, max_qr_codes_per_link, stats_history_days, custom_qr_refs, max_api_tokens, api_token_ttls, qr_stats, preview_refresh_min_days, link_passwords, max_notification_subscriptions, audit_days, max_visitor_period_days, max_upload_mb, storage_mb, assistant_questions_monthly, city_stats, conversions_monthly, max_monitored_hosts, health_check_minutes) VALUES
	('root',      NULL,   25,    false, 1,   5,    2592000,  1, false, 2,  1,  3,   1,   0,  false, false, false, 3, 1,  30, false, 0, '30d,90d,365d', false, 30, false, 1, 0, 1, 10, 100, 0, false, 0, 0, 60),
	('anonymous', 'root', 0,     false, 0,   0,    86400,    0, false, 0,  0,  0,   0,   0,  false, false, false, 1, 1,  0, false, 0, '30d,90d,365d', false, 30, false, 0, 0, 1, 10, 100, 0, false, 0, 0, 60),
	('def:org:0', 'root', 25,    false, 1,   5,    2592000,  1, false, 2,  1,  3,   1,   0,  false, false, false, 3, 1,  30, false, 0, '30d,90d,365d', false, 30, false, 1, 0, 1, 10, 100, 0, false, 0, 0, 60),
	('def:usr:0', 'root', 25,    false, 1,   5,    2592000,  1, false, 2,  1,  3,   1,   0,  false, false, false, 3, 1,  30, false, 0, '30d,90d,365d', false, 30, false, 1, 0, 1, 10, 100, 0, false, 0, 0, 60),
	('def:org:1', 'root', 500,   true,  10,  100,  31536000, 2, true,  5,  3,  25,  10,  3,  true,  true,  false, 5, 5,  365, true, 2, '30d,90d,365d,never', true, 7, true, 5, 30, 31, 25, 1024, 0, false, 1000, 3, 15),
	('def:usr:1', 'root', 500,   true,  10,  100,  31536000, 2, true,  5,  3,  25,  10,  3,  true,  true,  false, 5, 5,  365, true, 2, '30d,90d,365d,never', true, 7, true, 5, 30, 31, 25, 1024, 0, false, 1000, 3, 15),
	('def:org:2', 'root', 10000, true,  100, 1000, 0,        3, true,  25, 10, 250, 100, 25, true,  true,  true,  10, 25, 730, true, 10, '30d,90d,365d,never', true, 1, true, 25, 365, 92, 50, 10240, 200, true, 25000, 10, 5),
	('def:usr:2', 'root', 10000, true,  100, 1000, 0,        3, true,  25, 10, 250, 100, 25, true,  true,  true,  10, 25, 730, true, 10, '30d,90d,365d,never', true, 1, true, 25, 365, 92, 50, 10240, 200, true, 25000, 10, 5),
	('def:org:3', 'root', -1,    true,  -1,  -1,   0,        3, true,  -1, -1, -1,  -1,  -1, true,  true,  true,  -1, -1, -1, true, -1, '30d,90d,365d,never', true, 1, true, -1, -1, 366, 100, -1, 2000, true, -1, 50, 1),
	('def:usr:3', 'root', -1,    true,  -1,  -1,   0,        3, true,  -1, -1, -1,  -1,  -1, true,  true,  true,  -1, -1, -1, true, -1, '30d,90d,365d,never', true, 1, true, -1, -1, 366, 100, -1, 2000, true, -1, 50, 1)
ON CONFLICT (id) DO NOTHING;

CREATE INDEX IF NOT EXISTS idx_entitlement_parent ON entitlement (parent_id);

CREATE TABLE IF NOT EXISTS organization (
	id UUID PRIMARY KEY,
	name VARCHAR(255) NOT NULL,
	status VARCHAR(16) CHECK (status IN ('active', 'blocked', 'cancelled', 'deleted')),
	status_note TEXT NOT NULL DEFAULT '',  -- moderation reason when blocked/cancelled (superadmin or auto)
	blocked_attempts INT NOT NULL DEFAULT 0,  -- running count of flagged URL-creation attempts by members
	expected_country CHAR(2) NOT NULL DEFAULT '',  -- ISO-3166 alpha-2 geo hint; coarse fallback when a click's IP geo is UNKNOWN (mobile CGNAT, corporate egress)
	utm_passthrough BOOLEAN NOT NULL DEFAULT false,  -- org default for links that inherit: forward utm_*/qr= to the target (docs/UTM.md)
	-- Conversion tracking (docs/CONVERSIONS.md): the default for links that inherit (append lnk_cid to the
	-- target), the attribution model and the attribution window in days.
	conversion_tracking BOOLEAN NOT NULL DEFAULT false,
	conversion_model VARCHAR(5) NOT NULL DEFAULT 'last' CONSTRAINT organization_conversion_model_check CHECK (conversion_model IN ('last', 'first')),
	conversion_window_days SMALLINT NOT NULL DEFAULT 90 CONSTRAINT organization_conversion_window_check CHECK (conversion_window_days BETWEEN 1 AND 365),
	-- Automatic link-preview refresh (docs/LINK_PREVIEW.md): NULL = platform default, 0 = off, else days
	-- (never faster than the plan's preview_refresh_min_days).
	preview_refresh_days SMALLINT CONSTRAINT organization_preview_refresh_days_check CHECK (preview_refresh_days BETWEEN 0 AND 365),
	-- Visitor counting period (docs/CLICK_EVENTS.md, "Visitors"): NULL = platform default (never longer
	-- than the plan's max_visitor_period_days).
	visitor_period VARCHAR(8) CHECK (visitor_period IN ('day', 'week', 'month', 'quarter', 'year')),
	-- Numeric subscription plan: 0 = free, higher = more entitled. This is the BILLING
	-- pointer (which `plan` tier the org pays for). Capabilities are resolved separately via
	-- entitlement_id -> the org's own override bundle -> def:org:<plan> -> root.
	plan INT NOT NULL DEFAULT 0,
	-- The org's own (initially empty) capability override bundle. Its parent is def:org:<plan>.
	entitlement_id VARCHAR(32) REFERENCES entitlement(id),
	created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
	updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

-- Cached URL-risk verdicts (phishing/malware screening). Keyed by scope-prefixed normalized
-- target ('h:<host>' or 'u:<url>'); dedupes across short URLs and persists external (paid)
-- verdicts so popular/repeat targets aren't re-queried. expires_at drives TTL + re-scan.
CREATE TABLE IF NOT EXISTS url_verdict (
	cache_key  TEXT PRIMARY KEY,
	risk       SMALLINT NOT NULL,      -- urlrisk.Risk (0 unknown,1 safe,2 suspicious,3 malicious)
	scope      SMALLINT NOT NULL,      -- urlrisk.Scope (0 url, 1 host)
	detector   VARCHAR(32) NOT NULL DEFAULT '',
	reason     TEXT NOT NULL DEFAULT '',
	expires_at TIMESTAMPTZ NOT NULL,
	updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS idx_url_verdict_expires ON url_verdict (expires_at);

CREATE TABLE IF NOT EXISTS customer (
	id UUID PRIMARY KEY,
	email VARCHAR(255) NOT NULL,
	name VARCHAR(255) NOT NULL,
	status VARCHAR(16) CHECK (status IN ('active', 'blocked', 'cancelled', 'deleted')),
	status_note TEXT NOT NULL DEFAULT '',  -- moderation reason when blocked/cancelled (superadmin or auto)
	blocked_attempts INT NOT NULL DEFAULT 0,  -- running count of this user's flagged URL-creation attempts
	-- Local auth (AUTH_MODE=local): bcrypt hash (NULL = external IdP / dev user), verified flag, and the
	-- password-changed anchor that makes reset tokens single-use. See docs/AUTH.md.
	password_hash TEXT,
	email_verified BOOLEAN NOT NULL DEFAULT false,
	pw_changed_at TIMESTAMPTZ,
	-- Personal billing tier for an org-less (independent) user — mirrors organization.plan.
	plan INT NOT NULL DEFAULT 0,
	-- The user's personal capability override bundle; its parent is def:usr:<plan>.
	entitlement_id VARCHAR(32) REFERENCES entitlement(id),
	created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
	updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
-- Case-insensitive email uniqueness for live accounts (cancelled/deleted rows may repeat an email).
CREATE UNIQUE INDEX IF NOT EXISTS idx_customer_email_live ON customer (lower(email)) WHERE status NOT IN ('cancelled', 'deleted');

-- One-time sign-in codes (passwordless login). The code is the auth tool; 'channel' is how it's
-- delivered (email now, SMS/WhatsApp later). See shared/service/logincode.
CREATE TABLE IF NOT EXISTS login_code (
	channel     VARCHAR(16)  NOT NULL,
	destination VARCHAR(255) NOT NULL,
	code_hash   TEXT         NOT NULL,
	expires_at  TIMESTAMPTZ  NOT NULL,
	attempts    INT          NOT NULL DEFAULT 0,
	created_at  TIMESTAMPTZ  NOT NULL DEFAULT now(),
	PRIMARY KEY (channel, destination)
);

-- External social logins (Google/Facebook/GitHub/…) linked to a customer; one person, many providers.
CREATE TABLE IF NOT EXISTS auth_identity (
	customer_id UUID         NOT NULL REFERENCES customer(id) ON DELETE CASCADE,
	provider    VARCHAR(32)  NOT NULL,
	subject     VARCHAR(255) NOT NULL,
	email       VARCHAR(255) NOT NULL DEFAULT '',
	created_at  TIMESTAMPTZ  NOT NULL DEFAULT now(),
	PRIMARY KEY (provider, subject)
);
CREATE INDEX IF NOT EXISTS idx_auth_identity_customer ON auth_identity (customer_id);

-- Platform-scoped roles (superadmin; later support/billing). Not tied to any org:
-- a superadmin has power over orgs that do not exist yet, so it cannot be a membership.
CREATE TABLE IF NOT EXISTS platform_role (
	customer_id UUID NOT NULL REFERENCES customer(id) ON DELETE CASCADE,
	role VARCHAR(32) NOT NULL CHECK (role IN ('superadmin')),
	PRIMARY KEY (customer_id, role)
);

-- Operator-editable platform configuration. Values override env vars at runtime (env is the
-- fallback). Non-secret settings only for now; secret values (e.g. API keys) are postponed
-- and stay env-only. See docs/SETTINGS note in the roadmap.
CREATE TABLE IF NOT EXISTS platform_setting (
	key        TEXT PRIMARY KEY,
	value      TEXT NOT NULL,
	is_secret  BOOLEAN NOT NULL DEFAULT FALSE,
	updated_by UUID REFERENCES customer(id) ON DELETE SET NULL,
	updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

-- Org-scoped roles: the many-to-many access source of truth between users and orgs.
CREATE TABLE IF NOT EXISTS membership (
	customer_id UUID NOT NULL REFERENCES customer(id) ON DELETE CASCADE,
	organization_id UUID NOT NULL REFERENCES organization(id) ON DELETE CASCADE,
	role VARCHAR(16) NOT NULL CHECK (role IN ('admin', 'member')),
	-- Optional per-member capability override within this org; parent is the org's bundle.
	-- Created lazily, only when an admin first sets an override for this member.
	entitlement_id VARCHAR(32) REFERENCES entitlement(id),
	created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
	updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
	PRIMARY KEY (customer_id, organization_id)
);

-- Brand/short-code protections. An org requests to protect its own domain (so look-alike
-- TARGETS are flagged) or a short code (so nobody else can register e.g. 302.ws/cnn). A
-- superadmin approves/rejects; only 'approved' rows are enforced. skeleton is the confusable
-- skeleton used for matching. A kind+skeleton may only be approved once (first brand wins).
CREATE TABLE IF NOT EXISTS protected_entry (
	id              UUID PRIMARY KEY,
	kind            VARCHAR(16) NOT NULL CHECK (kind IN ('domain', 'shortcode')),
	value           VARCHAR(255) NOT NULL,  -- registrable domain or the short code
	skeleton        VARCHAR(255) NOT NULL,  -- confusable skeleton for matching
	organization_id UUID NOT NULL REFERENCES organization(id) ON DELETE CASCADE,
	status          VARCHAR(16) NOT NULL DEFAULT 'pending' CHECK (status IN ('pending', 'approved', 'rejected')),
	requested_by    UUID REFERENCES customer(id),
	reviewed_by     UUID REFERENCES customer(id),
	review_note     TEXT NOT NULL DEFAULT '',
	created_at      TIMESTAMPTZ NOT NULL DEFAULT now(),
	updated_at      TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS idx_protected_entry_org ON protected_entry (organization_id);
CREATE INDEX IF NOT EXISTS idx_protected_entry_lookup ON protected_entry (kind, status, skeleton);
CREATE UNIQUE INDEX IF NOT EXISTS idx_protected_entry_approved ON protected_entry (kind, skeleton) WHERE status = 'approved';

-- Automatically-blocked shorten attempts (phishing/malware target, or a reserved short code),
-- logged so a superadmin can review and OVERRIDE false positives. status='allowed' is an
-- override: the screening then lets that value through. norm is the match key (lowercased
-- target, or code skeleton); deduped per (kind, norm) with an attempt counter.
CREATE TABLE IF NOT EXISTS blocked_attempt (
	id              UUID PRIMARY KEY,
	kind            VARCHAR(16) NOT NULL CHECK (kind IN ('target', 'shortcode')),
	value           VARCHAR(2048) NOT NULL,  -- the target URL or the short code, as submitted
	norm            VARCHAR(2048) NOT NULL,  -- normalized match key
	reason          TEXT NOT NULL DEFAULT '',
	detector        VARCHAR(32) NOT NULL DEFAULT '',
	organization_id UUID REFERENCES organization(id) ON DELETE SET NULL,
	customer_id     UUID REFERENCES customer(id) ON DELETE SET NULL,  -- the submitter (null = anonymous quick-shorten)
	attempts        INT NOT NULL DEFAULT 1,
	status          VARCHAR(16) NOT NULL DEFAULT 'blocked' CHECK (status IN ('blocked', 'allowed')),
	reviewed_by     UUID REFERENCES customer(id),
	review_note     TEXT NOT NULL DEFAULT '',  -- superadmin's note when overriding
	created_at      TIMESTAMPTZ NOT NULL DEFAULT now(),
	updated_at      TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE UNIQUE INDEX IF NOT EXISTS idx_blocked_attempt_norm ON blocked_attempt (kind, norm);

-- One raw row per flagged attempt (migration 0061, docs/FRAUD_EVENTS.md): the platform-wide fraud trend is
-- aggregated from it on read, in the viewer's time zone and by detector/kind. blocked_attempt is deduplicated
-- per value and can't give a time series. A plain table (small volume): rows older than 400 days are deleted
-- by the click job.
CREATE TABLE IF NOT EXISTS blocked_event (
	ts          TIMESTAMPTZ  NOT NULL DEFAULT now(),
	kind        VARCHAR(16)  NOT NULL CHECK (kind IN ('target', 'shortcode')),
	detector    VARCHAR(32)  NOT NULL DEFAULT '',  -- heuristic | webrisk | parse | reservation; '' = not recorded (history)
	reason      VARCHAR(255) NOT NULL DEFAULT '',
	org_id      UUID REFERENCES organization(id) ON DELETE SET NULL,
	customer_id UUID REFERENCES customer(id) ON DELETE SET NULL,  -- the submitter (null = anonymous)
	attempt_id  UUID REFERENCES blocked_attempt(id) ON DELETE SET NULL,  -- its row in the dedup log
	n           INT          NOT NULL DEFAULT 1 CHECK (n > 0)  -- attempts in the row: 1, or a day's count from history
);
CREATE INDEX IF NOT EXISTS idx_blocked_event_ts ON blocked_event (ts);

CREATE TABLE IF NOT EXISTS campaign (
	id UUID PRIMARY KEY,
	name VARCHAR(255) NOT NULL,
    valid_from TIMESTAMPTZ NOT NULL DEFAULT now(),
    valid_until TIMESTAMPTZ NOT NULL DEFAULT '2050-01-01 00:00:00+00',
	organization_id UUID REFERENCES organization(id),
	customer_id UUID REFERENCES customer(id),
	status VARCHAR(16) CHECK (status IN ('active', 'cancelled', 'deleted')),
	created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
	updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE TABLE IF NOT EXISTS shorturl (
	key VARCHAR(32) PRIMARY KEY,
	is_custom BOOLEAN DEFAULT FALSE,
	target VARCHAR(2048) NOT NULL,
    valid_from TIMESTAMPTZ NOT NULL DEFAULT now(),
    valid_until TIMESTAMPTZ NOT NULL DEFAULT '2050-01-01 00:00:00+00',
	campaign_id UUID REFERENCES campaign(id),
	organization_id UUID REFERENCES organization(id),
	customer_id UUID REFERENCES customer(id),
	status VARCHAR(16) CHECK (status IN ('active', 'cancelled', 'deleted')),
	total_limit int NOT NULL DEFAULT 2147483647,
	daily_limit int NOT NULL DEFAULT 2147483647,
	hourly_limit int NOT NULL DEFAULT 2147483647,
	-- Optional: resolve this short URL to a landing page. FK added after landingpage below
	-- (declared later in this file). ON DELETE SET NULL detaches links instead of cascading.
	landing_page_id UUID,
	-- Optional: resolve this short URL through a router (a transparent decision station). FK added
	-- after router below. Takes precedence over landing_page_id/target when set.
	router_id UUID,
	-- Forward utm_*/qr= from the click to the target: NULL = inherit organization.utm_passthrough,
	-- true/false = per-link override (docs/UTM.md).
	utm_passthrough BOOLEAN,
	-- Append lnk_cid=<click id> to the target for conversion tracking: NULL = inherit
	-- organization.conversion_tracking, true/false = per-link override (docs/CONVERSIONS.md).
	conversion_tracking BOOLEAN,
	-- Optional password (docs/LINK_PASSWORD.md): a bcrypt hash, NULL = not protected. The version is
	-- bumped on every set/change/remove so outstanding "unlocked" cookies stop working.
	password_hash TEXT,
	password_version INT NOT NULL DEFAULT 0,
	-- Optional custom password page (a landing page of the "password" template) shown instead of the
	-- built-in password form; NULL = the built-in one. FK added after landingpage below.
	password_page_id UUID,
	-- How long a browser stays unlocked after the right password: 0 = ask every time, NULL = the
	-- platform default (LINK_PASSWORD_REMEMBER, 12 hours unless set); at most 365 days.
	password_remember_seconds INT CONSTRAINT shorturl_password_remember_range CHECK (password_remember_seconds BETWEEN 0 AND 31536000),
	-- The host of the target (docs/LINK_HEALTH.md): lower case, no user info, no port, no trailing dot; NULL when
	-- the target isn't an absolute URL. Mirrors linkhealth.HostOf.
	target_host TEXT GENERATED ALWAYS AS
		(NULLIF(rtrim(lower(substring(target from '^[A-Za-z][A-Za-z0-9+.-]*://(?:[^@/?#]*@)?([^/?#:@\[\]]+)')), '.'), '')) STORED,
	-- What the redirect does while the monitored target is down (docs/LINK_HEALTH.md, maintained by the checker):
	-- NULL = the normal redirect, '' = the "temporarily unavailable" page, otherwise the backup URL to use.
	failover TEXT,
	created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
	updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

-- Per-link QR-code design (colours, logo, frame, dot style…). The QR encodes the short URL;
-- this stores only its visual styling so it reopens as saved. One row per short URL.
CREATE TABLE IF NOT EXISTS shorturl_qr (
	key TEXT PRIMARY KEY REFERENCES shorturl(key) ON DELETE CASCADE,
	config JSONB NOT NULL DEFAULT '{}',
	updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

-- Cached Open Graph preview of a short link's target (title/description/image), fetched on create.
-- Served to messenger/social crawlers so a shared short link shows a thumbnail card. One row per link.
CREATE TABLE IF NOT EXISTS link_preview (
	key VARCHAR(32) PRIMARY KEY REFERENCES shorturl(key) ON DELETE CASCADE,
	title TEXT NOT NULL DEFAULT '',
	description TEXT NOT NULL DEFAULT '',
	image TEXT NOT NULL DEFAULT '',
	fetched_at TIMESTAMPTZ NOT NULL DEFAULT now(),
	generated BOOLEAN,  -- the image is our generated card (not a re-hosted og:image); NULL = unknown (pre-0040)
	card_icon BYTEA,    -- the favicon drawn on a generated card (PNG ≤128px; NULL = monogram), for a redraw without fetching
	-- Automatic refresh (docs/LINK_PREVIEW.md). source_image: the target's og:image URL behind a re-hosted
	-- image ('' = generated card), to see a change without re-downloading. checked_at: the last successful
	-- fetch. auto_refresh: false = the owner keeps this preview. next_refresh_at: NULL = due.
	source_image TEXT NOT NULL DEFAULT '',
	checked_at TIMESTAMPTZ,
	auto_refresh BOOLEAN NOT NULL DEFAULT true,
	next_refresh_at TIMESTAMPTZ,
	unchanged_runs SMALLINT NOT NULL DEFAULT 0,  -- refreshes in a row that found nothing new (stretches the interval)
	failed_runs SMALLINT NOT NULL DEFAULT 0      -- refreshes in a row that failed (backs off)
);
CREATE INDEX IF NOT EXISTS idx_link_preview_next_refresh ON link_preview (next_refresh_at NULLS FIRST) WHERE auto_refresh;

-- The link owner's custom preview (title/description/image), each '' = use the captured value. Separate
-- from link_preview so an automatic re-capture never overwrites it. See docs/LINK_PREVIEW.md.
CREATE TABLE IF NOT EXISTS link_preview_override (
	key VARCHAR(32) PRIMARY KEY REFERENCES shorturl(key) ON DELETE CASCADE,
	title TEXT NOT NULL DEFAULT '',
	description TEXT NOT NULL DEFAULT '',
	image TEXT NOT NULL DEFAULT '',
	updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
	-- Same limits as the API (preview.MaxTitleRunes / MaxDescriptionRunes; char_length counts characters).
	CONSTRAINT link_preview_override_title_len CHECK (char_length(title) <= 300),
	CONSTRAINT link_preview_override_description_len CHECK (char_length(description) <= 1000),
	-- An override with nothing in it is stored as no row (SetOverride deletes it).
	CONSTRAINT link_preview_override_not_empty CHECK (title <> '' OR description <> '' OR image <> '')
);

CREATE TABLE IF NOT EXISTS landingpage (
	id UUID PRIMARY KEY,
	name VARCHAR(255) NOT NULL,
	template VARCHAR(255) NOT NULL,
	style VARCHAR(255) NOT NULL,
    valid_from TIMESTAMPTZ NOT NULL DEFAULT now(),
    valid_until TIMESTAMPTZ NOT NULL DEFAULT '2050-01-01 00:00:00+00',
	organization_id UUID REFERENCES organization(id),
	customer_id UUID REFERENCES customer(id),
	status VARCHAR(16) CHECK (status IN ('active', 'cancelled', 'deleted')),
	-- Editable page data (texts, colors, image URLs) — the source of truth the editor
	-- reads/writes. The served page is a baked static HTML generated from this.
	config JSONB NOT NULL DEFAULT '{}',
	-- Optional: a page sources its action buttons from this router. FK added after router below.
	router_id UUID,
	-- Where the baked HTML is stored: false = public landingpages/pages/, true = landingpages/private/
	-- (a password-protected link points at it; served by the app). Kept by landingpage.SyncPlacement.
	private BOOLEAN NOT NULL DEFAULT false,
	created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
	updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
);


-- shorturl.landing_page_id -> landingpage. Declared here (not inline above) because landingpage
-- is created after shorturl. DROP-then-ADD keeps it idempotent with only plain statements — no
-- dollar-quoted DO block, which some SQL clients mis-split on the inner ';'.
ALTER TABLE shorturl DROP CONSTRAINT IF EXISTS shorturl_landing_page_id_fkey;
ALTER TABLE shorturl ADD CONSTRAINT shorturl_landing_page_id_fkey
	FOREIGN KEY (landing_page_id) REFERENCES landingpage(id) ON DELETE SET NULL;
CREATE INDEX IF NOT EXISTS idx_shorturl_landing_page ON shorturl(landing_page_id);
-- shorturl.password_page_id -> landingpage, the same way: deleting the page falls back to the
-- built-in password form.
ALTER TABLE shorturl DROP CONSTRAINT IF EXISTS shorturl_password_page_id_fkey;
ALTER TABLE shorturl ADD CONSTRAINT shorturl_password_page_id_fkey
	FOREIGN KEY (password_page_id) REFERENCES landingpage(id) ON DELETE SET NULL;
CREATE INDEX IF NOT EXISTS idx_shorturl_password_page ON shorturl(password_page_id);

-- Router: a page-less decision graph. Picks one of N short-URL targets by evaluating ordered
-- conditions (mode=auto → redirect) or by letting the end user choose (mode=pick → buttons on a
-- page). condition_cel/condition_ui are unused until conditions ship; mode=pick drives P2 hubs.
CREATE TABLE IF NOT EXISTS router (
	id UUID PRIMARY KEY,
	name VARCHAR(255) NOT NULL,
	mode VARCHAR(16) NOT NULL DEFAULT 'auto' CHECK (mode IN ('auto', 'pick')),
	organization_id UUID REFERENCES organization(id),
	customer_id UUID REFERENCES customer(id),
	status VARCHAR(16) CHECK (status IN ('active', 'cancelled', 'deleted')),
	-- Fallback (auto) / primary choice (pick). A short URL; SET NULL if that link is deleted.
	default_target_key VARCHAR(32) REFERENCES shorturl(key) ON DELETE SET NULL,
	created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
	updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

-- One candidate exit per row, ordered by position. target_key is a short URL (screened + tracked).
CREATE TABLE IF NOT EXISTS router_branch (
	id UUID PRIMARY KEY,
	router_id UUID NOT NULL REFERENCES router(id) ON DELETE CASCADE,
	position INT NOT NULL,
	label VARCHAR(255),
	target_key VARCHAR(32) REFERENCES shorturl(key) ON DELETE SET NULL,
	condition_cel TEXT,          -- CEL; NULL = always eligible (conditions ship with P3)
	condition_ui JSONB,          -- structured simple-editor form; NULL = authored as raw CEL
	UNIQUE (router_id, position)
);
CREATE INDEX IF NOT EXISTS idx_router_branch_router ON router_branch(router_id);
CREATE INDEX IF NOT EXISTS idx_router_branch_target ON router_branch(target_key);

-- landingpage.router_id -> router (a page sources its buttons from a router). Declared here because
-- router is created after landingpage. Idempotent plain statements (no DO block).
ALTER TABLE landingpage DROP CONSTRAINT IF EXISTS landingpage_router_id_fkey;
ALTER TABLE landingpage ADD CONSTRAINT landingpage_router_id_fkey
	FOREIGN KEY (router_id) REFERENCES router(id) ON DELETE SET NULL;
CREATE INDEX IF NOT EXISTS idx_landingpage_router ON landingpage(router_id);

-- shorturl.router_id -> router (a transparent station). Declared here because router is created
-- after shorturl. Idempotent plain statements.
ALTER TABLE shorturl DROP CONSTRAINT IF EXISTS shorturl_router_id_fkey;
ALTER TABLE shorturl ADD CONSTRAINT shorturl_router_id_fkey
	FOREIGN KEY (router_id) REFERENCES router(id) ON DELETE SET NULL;
CREATE INDEX IF NOT EXISTS idx_shorturl_router ON shorturl(router_id);

-- Sealed context: an opaque token mapped to server-trusted parameters, consumed
-- SERVER-SIDE only (never redirected to — that would expose the payload). Reuses the
-- short-URL token/expiry/single-use idea but is a distinct type kept off /go/:key.
-- The org invitation is its first instance (payload = {organization_id, role}).
CREATE TABLE IF NOT EXISTS sealed_context (
	token VARCHAR(32) PRIMARY KEY,
	kind VARCHAR(32) NOT NULL,
	payload JSONB NOT NULL,
	email VARCHAR(255),
	organization_id UUID REFERENCES organization(id),
	created_by UUID REFERENCES customer(id),
	valid_until TIMESTAMPTZ NOT NULL,
	max_uses INT NOT NULL DEFAULT 1,
	used_count INT NOT NULL DEFAULT 0,
	accepted_at TIMESTAMPTZ,
	created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE INDEX IF NOT EXISTS idx_sealed_context_org ON sealed_context(organization_id);

CREATE INDEX IF NOT EXISTS idx_membership_customer ON membership(customer_id);

CREATE INDEX IF NOT EXISTS idx_membership_org ON membership(organization_id);

CREATE INDEX IF NOT EXISTS idx_campaign_customer ON campaign(customer_id);

CREATE INDEX IF NOT EXISTS idx_campaign_org ON campaign(organization_id);

CREATE INDEX IF NOT EXISTS idx_shorturl_customer ON shorturl(customer_id);

CREATE INDEX IF NOT EXISTS idx_shorturl_org ON shorturl(organization_id);

CREATE INDEX IF NOT EXISTS idx_shorturl_campaign ON shorturl(campaign_id);

CREATE INDEX IF NOT EXISTS idx_landingpage_customer ON landingpage(customer_id);

CREATE INDEX IF NOT EXISTS idx_landingpage_org ON landingpage(organization_id);


CREATE OR REPLACE FUNCTION set_updated_at()
RETURNS TRIGGER AS $$
BEGIN
  NEW.updated_at = now();
  RETURN NEW;
END;
$$ LANGUAGE plpgsql;

DROP TRIGGER IF EXISTS set_updated_at_organization_trigger ON organization;
CREATE TRIGGER set_updated_at_organization_trigger BEFORE UPDATE ON organization FOR EACH ROW EXECUTE FUNCTION set_updated_at();


DROP TRIGGER IF EXISTS set_updated_at_plan_trigger ON plan;
CREATE TRIGGER set_updated_at_plan_trigger BEFORE UPDATE ON plan FOR EACH ROW EXECUTE FUNCTION set_updated_at();

DROP TRIGGER IF EXISTS set_updated_at_entitlement_trigger ON entitlement;
CREATE TRIGGER set_updated_at_entitlement_trigger BEFORE UPDATE ON entitlement FOR EACH ROW EXECUTE FUNCTION set_updated_at();

DROP TRIGGER IF EXISTS set_updated_at_customer_trigger ON customer;
CREATE TRIGGER set_updated_at_customer_trigger BEFORE UPDATE ON customer FOR EACH ROW EXECUTE FUNCTION set_updated_at();

DROP TRIGGER IF EXISTS set_updated_at_membership_trigger ON membership;
CREATE TRIGGER set_updated_at_membership_trigger BEFORE UPDATE ON membership FOR EACH ROW EXECUTE FUNCTION set_updated_at();

DROP TRIGGER IF EXISTS set_updated_at_campaign_trigger ON campaign;
CREATE TRIGGER set_updated_at_campaign_trigger BEFORE UPDATE ON campaign FOR EACH ROW EXECUTE FUNCTION set_updated_at();

DROP TRIGGER IF EXISTS set_updated_at_shorturl_trigger ON shorturl;
CREATE TRIGGER set_updated_at_shorturl_trigger BEFORE UPDATE ON shorturl FOR EACH ROW EXECUTE FUNCTION set_updated_at();

DROP TRIGGER IF EXISTS set_updated_at_landingpage_trigger ON landingpage;
CREATE TRIGGER set_updated_at_landingpage_trigger BEFORE UPDATE ON landingpage FOR EACH ROW EXECUTE FUNCTION set_updated_at();

-- Billing (docs/BILLING.md): prices per currency, feature options and prices, subscriptions, payments.
-- Plan prices: one row per plan and currency, set by hand (never converted). annual_minor NULL =
-- monthly × 12 less the annual discount (system setting billing.annual_discount_percent).
CREATE TABLE IF NOT EXISTS plan_price (
	plan          INT        NOT NULL REFERENCES plan ON DELETE CASCADE,
	currency      VARCHAR(3) NOT NULL,
	monthly_minor INT        NOT NULL CHECK (monthly_minor >= 0),
	annual_minor  INT                 CHECK (annual_minor >= 0),
	PRIMARY KEY (plan, currency)
);

-- Feature prices: the sellable values (options) of a capability and each option's monthly price per
-- currency. A composed plan costs the sum of its options. Every composable feature has a free option
-- equal to the root value, so an empty composition costs 0.
CREATE TABLE IF NOT EXISTS feature_option (
	feature VARCHAR(64)  NOT NULL,   -- entitlement column, e.g. 'max_short_urls'
	value   VARCHAR(128) NOT NULL,   -- the capability value as text: '500', '-1', 'true', '30d,90d,365d,never'
	label   VARCHAR(64),             -- optional display text, e.g. 'Unlimited'
	sort    INT NOT NULL DEFAULT 0,
	PRIMARY KEY (feature, value)
);

CREATE TABLE IF NOT EXISTS feature_price (
	feature      VARCHAR(64)  NOT NULL,
	value        VARCHAR(128) NOT NULL,
	currency     VARCHAR(3)   NOT NULL,
	amount_minor INT          NOT NULL CHECK (amount_minor >= 0),  -- monthly price of this option
	PRIMARY KEY (feature, value, currency),
	FOREIGN KEY (feature, value) REFERENCES feature_option ON DELETE CASCADE
);

-- An organization's subscription: its plan, currency, period, the locked price (quote) and renewal date.
-- organization.plan stays the pointer entitlements read; billing writes it.
CREATE TABLE IF NOT EXISTS subscription (
	id             UUID PRIMARY KEY,
	org_id         UUID NOT NULL UNIQUE REFERENCES organization ON DELETE CASCADE,
	plan           INT  NOT NULL REFERENCES plan,
	currency       VARCHAR(3)  NOT NULL,
	period         VARCHAR(5)  NOT NULL CHECK (period IN ('month', 'year')),
	status         VARCHAR(10) NOT NULL CHECK (status IN ('trialing', 'active', 'past_due', 'canceled')),
	quote          JSONB NOT NULL,          -- the locked price: list, discount lines, final amount
	period_start   TIMESTAMPTZ NOT NULL,
	period_end     TIMESTAMPTZ NOT NULL,    -- renewal date
	trial_plan     INT REFERENCES plan,     -- (phase 4) while trialing: the plan granted
	trial_end      TIMESTAMPTZ,
	pending_plan   INT REFERENCES plan ON DELETE SET NULL,  -- a downgrade waiting for period_end
	pending_period VARCHAR(5) CHECK (pending_period IN ('month', 'year')),
	provider       VARCHAR(16) NOT NULL,    -- 'fake', later a real one
	provider_ref   VARCHAR(128),            -- the provider's customer / payment-method reference
	cancel_at_end  BOOLEAN NOT NULL DEFAULT false,
	retry_count    INT NOT NULL DEFAULT 0,  -- failed renewal attempts in a row (past_due)
	next_retry_at  TIMESTAMPTZ,             -- past_due: when the renewal is tried again
	created_at     TIMESTAMPTZ NOT NULL DEFAULT now(),
	updated_at     TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS idx_subscription_due ON subscription (period_end) WHERE status IN ('active', 'past_due');
-- 0055 fixed-term subscriptions: periods_billed = which payment the current period is; term_periods = N
-- payments then end (NULL = renews until cancelled); term_then_plan = the free plan after the term (NULL = Free)
ALTER TABLE subscription ADD COLUMN IF NOT EXISTS periods_billed INT NOT NULL DEFAULT 1 CONSTRAINT subscription_periods_billed_check CHECK (periods_billed >= 1);
ALTER TABLE subscription ADD COLUMN IF NOT EXISTS term_periods INT CONSTRAINT subscription_term_periods_check CHECK (term_periods >= 1);
ALTER TABLE subscription ADD COLUMN IF NOT EXISTS term_then_plan INT REFERENCES plan ON DELETE SET NULL;
-- 0066 payment providers: the billing country chosen at checkout (ISO-3166 alpha-2; picked the provider)
ALTER TABLE subscription ADD COLUMN IF NOT EXISTS billing_country VARCHAR(2);

CREATE TABLE IF NOT EXISTS payment (
	id              UUID PRIMARY KEY,
	org_id          UUID NOT NULL REFERENCES organization ON DELETE CASCADE,
	subscription    UUID REFERENCES subscription ON DELETE SET NULL,
	kind            VARCHAR(10) NOT NULL CHECK (kind IN ('initial', 'renewal', 'proration', 'refund')),
	amount_minor    INT NOT NULL,
	currency        VARCHAR(3) NOT NULL,
	quote           JSONB NOT NULL,          -- what this payment buys (plan, period, lines)
	status          VARCHAR(10) NOT NULL CHECK (status IN ('pending', 'succeeded', 'failed')),
	provider        VARCHAR(16) NOT NULL,
	provider_ref    VARCHAR(128),
	idempotency_key VARCHAR(128) UNIQUE,     -- renewals: subscription + period, so a retry never charges twice
	message         TEXT,                    -- failure reason from the provider
	created_by      UUID REFERENCES customer(id) ON DELETE SET NULL,
	created_at      TIMESTAMPTZ NOT NULL DEFAULT now(),
	updated_at      TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS idx_payment_org ON payment (org_id, created_at DESC);
-- 0054: refunds (kind 'refund', negative amount) link to the payment they refund; reason is required for them.
ALTER TABLE payment ADD COLUMN IF NOT EXISTS refund_of UUID REFERENCES payment(id) ON DELETE CASCADE;
ALTER TABLE payment ADD COLUMN IF NOT EXISTS reason TEXT;
CREATE INDEX IF NOT EXISTS idx_payment_refund_of ON payment (refund_of) WHERE refund_of IS NOT NULL;
-- 0066: an initial payment's billing country, copied to the subscription it starts.
ALTER TABLE payment ADD COLUMN IF NOT EXISTS billing_country VARCHAR(2);
ALTER TABLE payment DROP CONSTRAINT IF EXISTS payment_refund_of_kind;
ALTER TABLE payment ADD CONSTRAINT payment_refund_of_kind CHECK (refund_of IS NULL OR kind = 'refund');

-- Development only: organizations whose renewals the fake payment provider declines.
CREATE TABLE IF NOT EXISTS billing_fake_decline (
	org_id UUID PRIMARY KEY REFERENCES organization ON DELETE CASCADE
);

DROP TRIGGER IF EXISTS set_updated_at_subscription_trigger ON subscription;
CREATE TRIGGER set_updated_at_subscription_trigger BEFORE UPDATE ON subscription FOR EACH ROW EXECUTE FUNCTION set_updated_at();
DROP TRIGGER IF EXISTS set_updated_at_payment_trigger ON payment;
CREATE TRIGGER set_updated_at_payment_trigger BEFORE UPDATE ON payment FOR EACH ROW EXECUTE FUNCTION set_updated_at();

-- Today's prices become the USD price list.
INSERT INTO plan_price (plan, currency, monthly_minor)
SELECT plan, currency, price_cents FROM plan
ON CONFLICT (plan, currency) DO NOTHING;

-- Placeholder feature options and monthly USD prices (to be reviewed with pricing). The first option of
-- each feature is the free one and equals the root value.
INSERT INTO feature_option (feature, value, label, sort) VALUES
	('max_short_urls', '25', NULL, 0), ('max_short_urls', '500', NULL, 1), ('max_short_urls', '10000', NULL, 2), ('max_short_urls', '-1', 'Unlimited', 3),
	('custom_keys', 'false', NULL, 0), ('custom_keys', 'true', NULL, 1),
	('max_campaigns', '1', NULL, 0), ('max_campaigns', '10', NULL, 1), ('max_campaigns', '100', NULL, 2), ('max_campaigns', '-1', 'Unlimited', 3),
	('max_urls_per_campaign', '5', NULL, 0), ('max_urls_per_campaign', '100', NULL, 1), ('max_urls_per_campaign', '1000', NULL, 2), ('max_urls_per_campaign', '-1', 'Unlimited', 3),
	('max_ttl_seconds', '2592000', '30 days', 0), ('max_ttl_seconds', '31536000', '1 year', 1), ('max_ttl_seconds', '0', 'Unlimited', 2),
	('stats_level', '1', 'Total clicks', 0), ('stats_level', '2', 'Daily', 1), ('stats_level', '3', 'Hourly + geo', 2),
	('smart_routing', 'false', NULL, 0), ('smart_routing', 'true', NULL, 1),
	('max_seats', '2', NULL, 0), ('max_seats', '5', NULL, 1), ('max_seats', '25', NULL, 2), ('max_seats', '-1', 'Unlimited', 3),
	('max_landing_pages', '3', NULL, 0), ('max_landing_pages', '25', NULL, 1), ('max_landing_pages', '250', NULL, 2), ('max_landing_pages', '-1', 'Unlimited', 3),
	('max_routers', '1', NULL, 0), ('max_routers', '10', NULL, 1), ('max_routers', '100', NULL, 2), ('max_routers', '-1', 'Unlimited', 3),
	('max_brand_protections', '0', NULL, 0), ('max_brand_protections', '3', NULL, 1), ('max_brand_protections', '25', NULL, 2), ('max_brand_protections', '-1', 'Unlimited', 3),
	('custom_qr', 'false', NULL, 0), ('custom_qr', 'true', NULL, 1),
	('form_relay', 'false', NULL, 0), ('form_relay', 'true', NULL, 1),
	('brand_protection', 'false', NULL, 0), ('brand_protection', 'true', NULL, 1),
	('max_qr_codes_per_link', '1', NULL, 0), ('max_qr_codes_per_link', '5', NULL, 1), ('max_qr_codes_per_link', '25', NULL, 2), ('max_qr_codes_per_link', '-1', 'Unlimited', 3),
	('stats_history_days', '30', NULL, 0), ('stats_history_days', '365', NULL, 1), ('stats_history_days', '730', NULL, 2), ('stats_history_days', '-1', 'Unlimited', 3),
	('custom_qr_refs', 'false', NULL, 0), ('custom_qr_refs', 'true', NULL, 1),
	('max_api_tokens', '0', NULL, 0), ('max_api_tokens', '2', NULL, 1), ('max_api_tokens', '10', NULL, 2), ('max_api_tokens', '-1', 'Unlimited', 3),
	('api_token_ttls', '30d,90d,365d', NULL, 0), ('api_token_ttls', '30d,90d,365d,never', NULL, 1),
	('qr_stats', 'false', NULL, 0), ('qr_stats', 'true', NULL, 1),
	('preview_refresh_min_days', '30', 'Monthly', 0), ('preview_refresh_min_days', '7', 'Weekly', 1), ('preview_refresh_min_days', '1', 'Daily', 2),
	('link_passwords', 'false', NULL, 0), ('link_passwords', 'true', NULL, 1),
	('max_notification_subscriptions', '1', NULL, 0), ('max_notification_subscriptions', '5', NULL, 1), ('max_notification_subscriptions', '25', NULL, 2), ('max_notification_subscriptions', '-1', 'Unlimited', 3),
	('audit_days', '0', NULL, 0), ('audit_days', '30', NULL, 1), ('audit_days', '365', NULL, 2), ('audit_days', '-1', 'Unlimited', 3),
	('max_visitor_period_days', '1', 'A day', 0), ('max_visitor_period_days', '7', 'A week', 1), ('max_visitor_period_days', '31', 'A month', 2),
	('max_visitor_period_days', '92', '3 months', 3), ('max_visitor_period_days', '366', 'A year', 4),
	('max_upload_mb', '10', '10 MB', 0), ('max_upload_mb', '25', '25 MB', 1), ('max_upload_mb', '50', '50 MB', 2), ('max_upload_mb', '100', '100 MB', 3),
	('storage_mb', '100', '100 MB', 0), ('storage_mb', '1024', '1 GB', 1), ('storage_mb', '10240', '10 GB', 2), ('storage_mb', '102400', '100 GB', 3),
	('storage_mb', '-1', 'Unlimited', 4),
	('assistant_questions_monthly', '0', NULL, 0), ('assistant_questions_monthly', '200', NULL, 1), ('assistant_questions_monthly', '1000', NULL, 2),
	('assistant_questions_monthly', '2000', NULL, 3), ('assistant_questions_monthly', '-1', 'Unlimited', 4),
	('city_stats', 'false', NULL, 0), ('city_stats', 'true', NULL, 1),
	('conversions_monthly', '0', NULL, 0), ('conversions_monthly', '1000', NULL, 1), ('conversions_monthly', '10000', NULL, 2),
	('conversions_monthly', '100000', NULL, 3), ('conversions_monthly', '-1', 'Unlimited', 4),
	-- link health (0069, docs/LINK_HEALTH.md)
	('max_monitored_hosts', '0', NULL, 0), ('max_monitored_hosts', '10', NULL, 1), ('max_monitored_hosts', '25', NULL, 2), ('max_monitored_hosts', '50', NULL, 3),
	('health_check_minutes', '60', 'Hourly', 0), ('health_check_minutes', '15', 'Every 15 minutes', 1), ('health_check_minutes', '5', 'Every 5 minutes', 2), ('health_check_minutes', '1', 'Every minute', 3)
ON CONFLICT (feature, value) DO NOTHING;

INSERT INTO feature_price (feature, value, currency, amount_minor) VALUES
	('max_short_urls', '25', 'USD', 0), ('max_short_urls', '500', 'USD', 300), ('max_short_urls', '10000', 'USD', 1200), ('max_short_urls', '-1', 'USD', 4000),
	('custom_keys', 'false', 'USD', 0), ('custom_keys', 'true', 'USD', 200),
	('max_campaigns', '1', 'USD', 0), ('max_campaigns', '10', 'USD', 100), ('max_campaigns', '100', 'USD', 300), ('max_campaigns', '-1', 'USD', 800),
	('max_urls_per_campaign', '5', 'USD', 0), ('max_urls_per_campaign', '100', 'USD', 100), ('max_urls_per_campaign', '1000', 'USD', 200), ('max_urls_per_campaign', '-1', 'USD', 500),
	('max_ttl_seconds', '2592000', 'USD', 0), ('max_ttl_seconds', '31536000', 'USD', 100), ('max_ttl_seconds', '0', 'USD', 300),
	('stats_level', '1', 'USD', 0), ('stats_level', '2', 'USD', 200), ('stats_level', '3', 'USD', 500),
	('smart_routing', 'false', 'USD', 0), ('smart_routing', 'true', 'USD', 300),
	('max_seats', '2', 'USD', 0), ('max_seats', '5', 'USD', 300), ('max_seats', '25', 'USD', 1200), ('max_seats', '-1', 'USD', 3000),
	('max_landing_pages', '3', 'USD', 0), ('max_landing_pages', '25', 'USD', 200), ('max_landing_pages', '250', 'USD', 600), ('max_landing_pages', '-1', 'USD', 1500),
	('max_routers', '1', 'USD', 0), ('max_routers', '10', 'USD', 200), ('max_routers', '100', 'USD', 500), ('max_routers', '-1', 'USD', 1200),
	('max_brand_protections', '0', 'USD', 0), ('max_brand_protections', '3', 'USD', 300), ('max_brand_protections', '25', 'USD', 1000), ('max_brand_protections', '-1', 'USD', 2500),
	('custom_qr', 'false', 'USD', 0), ('custom_qr', 'true', 'USD', 200),
	('form_relay', 'false', 'USD', 0), ('form_relay', 'true', 'USD', 200),
	('brand_protection', 'false', 'USD', 0), ('brand_protection', 'true', 'USD', 500),
	('max_qr_codes_per_link', '1', 'USD', 0), ('max_qr_codes_per_link', '5', 'USD', 100), ('max_qr_codes_per_link', '25', 'USD', 300), ('max_qr_codes_per_link', '-1', 'USD', 600),
	('stats_history_days', '30', 'USD', 0), ('stats_history_days', '365', 'USD', 200), ('stats_history_days', '730', 'USD', 400), ('stats_history_days', '-1', 'USD', 1000),
	('custom_qr_refs', 'false', 'USD', 0), ('custom_qr_refs', 'true', 'USD', 100),
	('max_api_tokens', '0', 'USD', 0), ('max_api_tokens', '2', 'USD', 300), ('max_api_tokens', '10', 'USD', 800), ('max_api_tokens', '-1', 'USD', 2000),
	('api_token_ttls', '30d,90d,365d', 'USD', 0), ('api_token_ttls', '30d,90d,365d,never', 'USD', 200),
	('qr_stats', 'false', 'USD', 0), ('qr_stats', 'true', 'USD', 200),
	('preview_refresh_min_days', '30', 'USD', 0), ('preview_refresh_min_days', '7', 'USD', 100), ('preview_refresh_min_days', '1', 'USD', 300),
	('link_passwords', 'false', 'USD', 0), ('link_passwords', 'true', 'USD', 200),
	('max_notification_subscriptions', '1', 'USD', 0), ('max_notification_subscriptions', '5', 'USD', 200), ('max_notification_subscriptions', '25', 'USD', 500), ('max_notification_subscriptions', '-1', 'USD', 1200),
	('audit_days', '0', 'USD', 0), ('audit_days', '30', 'USD', 200), ('audit_days', '365', 'USD', 600), ('audit_days', '-1', 'USD', 1200),
	('max_visitor_period_days', '1', 'USD', 0), ('max_visitor_period_days', '7', 'USD', 100), ('max_visitor_period_days', '31', 'USD', 200),
	('max_visitor_period_days', '92', 'USD', 300), ('max_visitor_period_days', '366', 'USD', 500),
	('max_upload_mb', '10', 'USD', 0), ('max_upload_mb', '25', 'USD', 100), ('max_upload_mb', '50', 'USD', 200), ('max_upload_mb', '100', 'USD', 400),
	('storage_mb', '100', 'USD', 0), ('storage_mb', '1024', 'USD', 200), ('storage_mb', '10240', 'USD', 600), ('storage_mb', '102400', 'USD', 2000),
	('storage_mb', '-1', 'USD', 4000),
	('assistant_questions_monthly', '0', 'USD', 0), ('assistant_questions_monthly', '200', 'USD', 100), ('assistant_questions_monthly', '1000', 'USD', 400),
	('assistant_questions_monthly', '2000', 'USD', 700), ('assistant_questions_monthly', '-1', 'USD', 1500),
	('city_stats', 'false', 'USD', 0), ('city_stats', 'true', 'USD', 300),
	('conversions_monthly', '0', 'USD', 0), ('conversions_monthly', '1000', 'USD', 300), ('conversions_monthly', '10000', 'USD', 900),
	('conversions_monthly', '100000', 'USD', 2900), ('conversions_monthly', '-1', 'USD', 4900),
	('max_monitored_hosts', '0', 'USD', 0), ('max_monitored_hosts', '10', 'USD', 100), ('max_monitored_hosts', '25', 'USD', 200), ('max_monitored_hosts', '50', 'USD', 300),
	('health_check_minutes', '60', 'USD', 0), ('health_check_minutes', '15', 'USD', 100), ('health_check_minutes', '5', 'USD', 300), ('health_check_minutes', '1', 'USD', 800)
ON CONFLICT (feature, value, currency) DO NOTHING;

-- Plan access (docs/BILLING.md, "Who sees and edits a plan"): no plan kinds, just who owns, sees and
-- edits a plan, where it is shown and how it is priced. Existing plans are platform plans for everyone.
ALTER TABLE plan ADD COLUMN IF NOT EXISTS owner_org_id UUID;  -- NULL = a platform plan; no FK: plans are kept as history after their organization is deleted
ALTER TABLE plan ADD COLUMN IF NOT EXISTS audience VARCHAR(8) NOT NULL DEFAULT 'everyone';     -- owner | everyone: who sees it on the plans page
ALTER TABLE plan ADD COLUMN IF NOT EXISTS editors VARCHAR(10) NOT NULL DEFAULT 'superadmin';   -- owner | superadmin: who may change it
ALTER TABLE plan ADD COLUMN IF NOT EXISTS section VARCHAR(4) NOT NULL DEFAULT 'main';          -- main | more: main plan cards or the "Custom plans" section
ALTER TABLE plan ADD COLUMN IF NOT EXISTS pricing VARCHAR(8) NOT NULL DEFAULT 'fixed';         -- fixed (plan_price) | composed (sum of feature prices)
ALTER TABLE plan ADD COLUMN IF NOT EXISTS sort INT NOT NULL DEFAULT 0;
ALTER TABLE plan ADD COLUMN IF NOT EXISTS replaced_by INT;   -- an organization's edit of a plan in use made this newer version
ALTER TABLE plan DROP CONSTRAINT IF EXISTS plan_audience_check;
ALTER TABLE plan ADD CONSTRAINT plan_audience_check CHECK (audience IN ('owner', 'everyone'));
ALTER TABLE plan DROP CONSTRAINT IF EXISTS plan_editors_check;
ALTER TABLE plan ADD CONSTRAINT plan_editors_check CHECK (editors IN ('owner', 'superadmin'));
ALTER TABLE plan DROP CONSTRAINT IF EXISTS plan_section_check;
ALTER TABLE plan ADD CONSTRAINT plan_section_check CHECK (section IN ('main', 'more'));
ALTER TABLE plan DROP CONSTRAINT IF EXISTS plan_pricing_check;
ALTER TABLE plan ADD CONSTRAINT plan_pricing_check CHECK (pricing IN ('fixed', 'composed'));
-- other organizations may pay for an everyone plan, so only superadmins edit it
ALTER TABLE plan DROP CONSTRAINT IF EXISTS plan_everyone_superadmin_check;
ALTER TABLE plan ADD CONSTRAINT plan_everyone_superadmin_check CHECK (audience <> 'everyone' OR editors = 'superadmin');
CREATE INDEX IF NOT EXISTS idx_plan_owner ON plan (owner_org_id) WHERE owner_org_id IS NOT NULL;
-- the seeded plans keep their order
UPDATE plan SET sort = plan WHERE sort = 0 AND plan < 1000;
-- New plans take ids from 1000 up (the seeded ones keep 0–3), so def:org:N / def:usr:N keeps working.
CREATE SEQUENCE IF NOT EXISTS plan_id_seq START WITH 1000 MINVALUE 1000;

-- statistics: one raw row per click (migration 0045, docs/CLICK_EVENTS.md)
CREATE TABLE IF NOT EXISTS click_event (
	ts           TIMESTAMPTZ NOT NULL,
	key          VARCHAR(32) NOT NULL,          -- the short link; no FK (a trigger on shorturl deletes and moves rows)
	org_id       UUID,                          -- the link's organization (NULL = a guest link); kept in step by a trigger
	bot          BOOLEAN     NOT NULL DEFAULT false,
	country      VARCHAR(8)  NOT NULL,          -- ISO 3166 alpha-2, or UNKNOWN
	referrer     VARCHAR(64) NOT NULL,          -- normalized host, (direct) or (other)
	device       VARCHAR(8)  NOT NULL,          -- desktop | mobile | tablet | other
	os           VARCHAR(10) NOT NULL,          -- windows | macos | linux | ios | android | chromeos | other
	browser      VARCHAR(8)  NOT NULL,          -- chrome | safari | firefox | edge | opera | ie | other
	qr           VARCHAR(64),                   -- a QR scan's ref ((unknown) when not registered on the link); NULL = not a QR scan
	ref          VARCHAR(64),                   -- ?ref= / ?via=
	utm_source   VARCHAR(64),
	utm_medium   VARCHAR(64),
	utm_campaign VARCHAR(64),
	visitor      BIGINT,                        -- anonymous visitor code (migration 0046); NULL = unknown
	-- flows (migration 0048, docs/FLOWS.md); NULL = not part of a flow
	to_router    UUID,                          -- the router this click's link went through
	to_page      UUID,                          -- the landing page this click's link opened
	from_router  UUID,                          -- a router picked this link inside the redirect (a hop)
	from_page    UUID,                          -- a page's exit: the ?from=p.<id> tag, validated against the link's org
	-- city geo (migration 0067, docs/ANALYTICS.md "Cities"); NULL = unknown. Never coordinates.
	region       VARCHAR(64),                   -- first-level subdivision, English name
	city         VARCHAR(64),                   -- city, English name
	click_id     BIGINT                         -- the id sent to the target as lnk_cid (migration 0068, docs/CONVERSIONS.md); NULL = none
) PARTITION BY RANGE (ts);

-- Per link (charts of a link or a few, the limit checks) and per organization (org-wide charts).
CREATE INDEX IF NOT EXISTS idx_click_event_key ON click_event (key, ts);
CREATE INDEX IF NOT EXISTS idx_click_event_org ON click_event (org_id, ts);
-- A conversion finds its click by id (the id's embedded time narrows it to a partition or two).
CREATE INDEX IF NOT EXISTS idx_click_event_click_id ON click_event (click_id) WHERE click_id IS NOT NULL;

-- Exits that are not a click of a short link: a page's other links (tel:, mailto:, messengers, plain URLs),
-- reported by the page's beacon, and a router's password-protected branch (the visitor is sent to that link,
-- whose own click is recorded when it opens). Humans only. Partitioned by month with click_event: the same
-- partition function creates both, the click job drops and archives both.
CREATE TABLE IF NOT EXISTS exit_event (
	ts        TIMESTAMPTZ  NOT NULL,
	org_id    UUID,                          -- the source's organization; kept in step by triggers
	src_kind  VARCHAR(6)   NOT NULL CHECK (src_kind IN ('router', 'page')),
	src_id    UUID         NOT NULL,         -- the router / landing page; no FK (triggers delete and move rows)
	exit_kind VARCHAR(4)   NOT NULL CHECK (exit_kind IN ('link', 'url')),
	exit_id   VARCHAR(255) NOT NULL,         -- a short link key, or id:<stable id> / the normalized link
	label     VARCHAR(64)                    -- display label as the page showed it
) PARTITION BY RANGE (ts);
CREATE INDEX IF NOT EXISTS idx_exit_event_src ON exit_event (src_id, ts);

-- click_ensure_partition creates the partitions holding the month of `month` (idempotent, race-safe): one of
-- click_event and one of exit_event (migration 0048). Fresh rows become visible to index-only scans sooner
-- with a low insert-triggered autovacuum threshold.
CREATE OR REPLACE FUNCTION click_ensure_partition(month DATE) RETURNS TEXT AS $$
DECLARE
	start_at DATE := date_trunc('month', month)::DATE;
	suffix   TEXT := format('_y%sm%s', to_char(start_at, 'YYYY'), to_char(start_at, 'MM'));
	parent   TEXT;
BEGIN
	FOREACH parent IN ARRAY ARRAY['click_event', 'exit_event'] LOOP
		IF to_regclass(parent || suffix) IS NULL THEN
			BEGIN
				EXECUTE format('CREATE TABLE IF NOT EXISTS %I PARTITION OF %I FOR VALUES FROM (%L) TO (%L)'
					' WITH (autovacuum_vacuum_insert_scale_factor = 0.02)',
					parent || suffix, parent, start_at::TIMESTAMP AT TIME ZONE 'UTC', (start_at + INTERVAL '1 month')::TIMESTAMP AT TIME ZONE 'UTC');
			EXCEPTION WHEN duplicate_table OR unique_violation THEN
				NULL; -- another session created it first
			END;
		END IF;
	END LOOP;
	RETURN 'click_event' || suffix;
END;
$$ LANGUAGE plpgsql;

-- click_ensure_partitions makes sure the current month and the next `ahead` months have partitions.
CREATE OR REPLACE FUNCTION click_ensure_partitions(ahead INT) RETURNS VOID AS $$
DECLARE
	i INT;
BEGIN
	FOR i IN 0..ahead LOOP
		PERFORM click_ensure_partition((date_trunc('month', now() AT TIME ZONE 'UTC') + make_interval(months => i))::DATE);
	END LOOP;
END;
$$ LANGUAGE plpgsql;

SELECT click_ensure_partitions(2);

-- Clicks of months that were dropped (bots included): lifetime totals and total limits count them on top of click_event.
ALTER TABLE shorturl ADD COLUMN IF NOT EXISTS archived_clicks BIGINT NOT NULL DEFAULT 0;
-- The bot clicks among archived_clicks: total limits and lifetime totals count archived_clicks - archived_bot_clicks.
ALTER TABLE shorturl ADD COLUMN IF NOT EXISTS archived_bot_clicks BIGINT NOT NULL DEFAULT 0;

-- A deleted link takes its clicks with it (a custom key created again starts from zero); a link that moves
-- to another organization (or a guest link that is claimed) takes them along.
CREATE OR REPLACE FUNCTION shorturl_click_events() RETURNS TRIGGER AS $$
BEGIN
	IF TG_OP = 'DELETE' THEN
		DELETE FROM click_event WHERE key = OLD.key;
		RETURN OLD;
	END IF;
	UPDATE click_event SET org_id = NEW.organization_id WHERE key = NEW.key;
	RETURN NEW;
END;
$$ LANGUAGE plpgsql;

DROP TRIGGER IF EXISTS shorturl_click_events_delete ON shorturl;
CREATE TRIGGER shorturl_click_events_delete AFTER DELETE ON shorturl
	FOR EACH ROW EXECUTE FUNCTION shorturl_click_events();
DROP TRIGGER IF EXISTS shorturl_click_events_move ON shorturl;
CREATE TRIGGER shorturl_click_events_move AFTER UPDATE OF organization_id ON shorturl
	FOR EACH ROW WHEN (OLD.organization_id IS DISTINCT FROM NEW.organization_id) EXECUTE FUNCTION shorturl_click_events();

-- A deleted router or page takes its exit rows with it; one that moves to another organization takes them
-- along (click rows belong to their links and follow the links' own trigger).
CREATE OR REPLACE FUNCTION flow_source_exit_events() RETURNS TRIGGER AS $$
BEGIN
	IF TG_OP = 'DELETE' THEN
		DELETE FROM exit_event WHERE src_kind = TG_ARGV[0] AND src_id = OLD.id;
		RETURN OLD;
	END IF;
	UPDATE exit_event SET org_id = NEW.organization_id WHERE src_kind = TG_ARGV[0] AND src_id = NEW.id;
	RETURN NEW;
END;
$$ LANGUAGE plpgsql;

DROP TRIGGER IF EXISTS landingpage_exit_events_delete ON landingpage;
CREATE TRIGGER landingpage_exit_events_delete AFTER DELETE ON landingpage
	FOR EACH ROW EXECUTE FUNCTION flow_source_exit_events('page');
DROP TRIGGER IF EXISTS landingpage_exit_events_move ON landingpage;
CREATE TRIGGER landingpage_exit_events_move AFTER UPDATE OF organization_id ON landingpage
	FOR EACH ROW WHEN (OLD.organization_id IS DISTINCT FROM NEW.organization_id) EXECUTE FUNCTION flow_source_exit_events('page');
DROP TRIGGER IF EXISTS router_exit_events_delete ON router;
CREATE TRIGGER router_exit_events_delete AFTER DELETE ON router
	FOR EACH ROW EXECUTE FUNCTION flow_source_exit_events('router');
DROP TRIGGER IF EXISTS router_exit_events_move ON router;
CREATE TRIGGER router_exit_events_move AFTER UPDATE OF organization_id ON router
	FOR EACH ROW WHEN (OLD.organization_id IS DISTINCT FROM NEW.organization_id) EXECUTE FUNCTION flow_source_exit_events('router');

-- The secrets, one per organization and period (org_id NULL = links without an organization). The row is
-- kept after the period ends, with the secret wiped: the statistics need the period boundaries.
CREATE TABLE IF NOT EXISTS visitor_secret (
	id         UUID         PRIMARY KEY,
	org_id     UUID,                       -- no FK: the rows of a deleted organization are removed with it by the app
	period     VARCHAR(8)   NOT NULL,
	starts_at  TIMESTAMPTZ  NOT NULL,
	ends_at    TIMESTAMPTZ  NOT NULL,
	secret     BYTEA,                      -- encrypted with the application key (VISITOR_KEY); NULL once wiped
	created_at TIMESTAMPTZ  NOT NULL DEFAULT now()
);
-- at most one secret per organization starting at a moment (the race between two instances creating it)
CREATE UNIQUE INDEX IF NOT EXISTS idx_visitor_secret_start ON visitor_secret (COALESCE(org_id, '00000000-0000-0000-0000-000000000000'::UUID), starts_at);
CREATE INDEX IF NOT EXISTS idx_visitor_secret_live ON visitor_secret (ends_at) WHERE secret IS NOT NULL;

-- Archive files of dropped months (organizations on plans that keep stats without limit).
CREATE TABLE IF NOT EXISTS click_archive (
	id         UUID         PRIMARY KEY,
	month      DATE         NOT NULL,          -- first day of the month
	org_id     UUID         NOT NULL,
	location   TEXT         NOT NULL,          -- s3://bucket/prefix/key or file:///dir/key
	clicks     BIGINT       NOT NULL,
	exits      BIGINT       NOT NULL DEFAULT 0, -- exit_event rows in the same file (migration 0048)
	sha256     VARCHAR(64)  NOT NULL,
	bytes      BIGINT       NOT NULL,
	created_at TIMESTAMPTZ  NOT NULL DEFAULT now(),
	UNIQUE (month, org_id)
);






-- Several QR codes per short link. Each encodes <short url>?qr=<ref>, so scans are told apart.
CREATE TABLE IF NOT EXISTS qr_code (
	id         UUID PRIMARY KEY,
	key        VARCHAR(32)  NOT NULL REFERENCES shorturl(key) ON DELETE CASCADE,
	ref        VARCHAR(32)  NOT NULL,             -- [a-z0-9-], unique per link
	name       VARCHAR(128) NOT NULL DEFAULT '',
	config     JSONB        NOT NULL DEFAULT '{}', -- visual design, as shorturl_qr.config
	created_at TIMESTAMPTZ  NOT NULL DEFAULT now(),
	updated_at TIMESTAMPTZ  NOT NULL DEFAULT now(),
	UNIQUE (key, ref)
);

-- API tokens: a member's key for calling the API in one organization (docs/API_TOKENS.md).
CREATE TABLE IF NOT EXISTS api_token (
	id              UUID PRIMARY KEY,
	organization_id UUID         NOT NULL,
	customer_id     UUID         NOT NULL,
	name            VARCHAR(128) NOT NULL,
	prefix          VARCHAR(16)  NOT NULL,        -- the token's first characters, shown in lists
	token_hash      BYTEA        NOT NULL UNIQUE, -- SHA-256 of the token; the token itself is never stored
	created_at      TIMESTAMPTZ  NOT NULL DEFAULT now(),
	last_used_at    TIMESTAMPTZ,
	expires_at      TIMESTAMPTZ,                  -- NULL = never
	-- leaving the organization (or deleting it, or the account) deletes the member's tokens
	FOREIGN KEY (customer_id, organization_id) REFERENCES membership (customer_id, organization_id) ON DELETE CASCADE
);
CREATE INDEX IF NOT EXISTS idx_api_token_org ON api_token (organization_id);



-- Notification service (migration 0043, docs/NOTIFICATIONS.md): schema notify belongs to shared/service/notify
-- only; form_submission belongs to landing pages.
CREATE SCHEMA IF NOT EXISTS notify;

CREATE TABLE IF NOT EXISTS notify.subscription (
	id                   UUID PRIMARY KEY,
	org_id               UUID         NOT NULL,           -- no FK: the module owns no other domain's tables; org deletion cleans up via notify.DeleteOrg
	name                 VARCHAR(128) NOT NULL,
	enabled              BOOLEAN      NOT NULL DEFAULT true,
	event_types          TEXT[]       NOT NULL,
	filter               TEXT         NOT NULL DEFAULT '', -- CEL over the event; '' = every event
	preset               VARCHAR(16)  NOT NULL,           -- generic | slack | discord | teams | telegram
	transform            TEXT         NOT NULL DEFAULT '', -- custom jq; '' = the preset's template
	target               JSONB        NOT NULL,           -- url, method, headers, botToken, chatId (secrets: see docs)
	secret               TEXT         NOT NULL,           -- signing secret of generic webhooks
	created_by           UUID,
	consecutive_failures INT          NOT NULL DEFAULT 0,
	failing_since        TIMESTAMPTZ,                      -- first failure of the current failing streak
	disabled_reason      TEXT         NOT NULL DEFAULT '', -- set when the service disabled it (auto-disable)
	created_at           TIMESTAMPTZ  NOT NULL DEFAULT now(),
	updated_at           TIMESTAMPTZ  NOT NULL DEFAULT now(),
	CONSTRAINT subscription_preset_check CHECK (preset IN ('generic', 'slack', 'discord', 'teams', 'telegram'))
);
CREATE INDEX IF NOT EXISTS idx_notify_subscription_org ON notify.subscription (org_id);

CREATE TABLE IF NOT EXISTS notify.outbox (
	id         UUID PRIMARY KEY,                  -- the event id
	org_id     UUID        NOT NULL,
	type       VARCHAR(64) NOT NULL,
	payload    JSONB       NOT NULL,              -- the event envelope
	relay      JSONB,                             -- a page's own form relay (url/method/headers), not a subscription
	dedupe_key TEXT UNIQUE,                       -- drops a duplicate of a pending event (e.g. two clicks using up the same limit)
	created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
-- events are dispatched oldest first; clicks wait for their batch per organization
CREATE INDEX IF NOT EXISTS idx_notify_outbox_events ON notify.outbox (created_at) WHERE type <> 'link.clicked';
CREATE INDEX IF NOT EXISTS idx_notify_outbox_clicks ON notify.outbox (org_id, created_at) WHERE type = 'link.clicked';

CREATE TABLE IF NOT EXISTS notify.delivery (
	id               UUID PRIMARY KEY,
	org_id           UUID        NOT NULL,
	subscription_id  UUID REFERENCES notify.subscription (id) ON DELETE CASCADE, -- NULL = a page's form relay
	event_id         UUID        NOT NULL,
	event_type       VARCHAR(64) NOT NULL,
	event_count      INT         NOT NULL DEFAULT 1,  -- clicks in a link.clicked batch
	payload          JSONB       NOT NULL,            -- the envelope delivered (transformed at send time)
	relay            JSONB,                           -- the form relay target when subscription_id is NULL
	status           VARCHAR(16) NOT NULL DEFAULT 'pending',
	attempts         INT         NOT NULL DEFAULT 0,
	next_attempt_at  TIMESTAMPTZ NOT NULL DEFAULT now(), -- also the lease of a delivery being sent
	last_status_code INT,
	last_error       TEXT        NOT NULL DEFAULT '',
	response_excerpt TEXT        NOT NULL DEFAULT '',
	duration_ms      INT,
	delivered_at     TIMESTAMPTZ,
	created_at       TIMESTAMPTZ NOT NULL DEFAULT now(),
	updated_at       TIMESTAMPTZ NOT NULL DEFAULT now(),
	CONSTRAINT delivery_status_check CHECK (status IN ('pending', 'succeeded', 'failed', 'cancelled'))
);
CREATE INDEX IF NOT EXISTS idx_notify_delivery_due ON notify.delivery (next_attempt_at) WHERE status = 'pending';
CREATE INDEX IF NOT EXISTS idx_notify_delivery_subscription ON notify.delivery (subscription_id, created_at DESC);
CREATE INDEX IF NOT EXISTS idx_notify_delivery_event ON notify.delivery (event_id);
CREATE INDEX IF NOT EXISTS idx_notify_delivery_created ON notify.delivery (created_at);

-- Inbox and system alerts (migration 0063, docs/INBOX.md): part of schema notify, owned by shared/service/notify.
--   alert       one row per organization × alert key × subject: open or resolved (dedup, resolve, cool-down)
--   inbox_item  what a user sees under the bell: from system.alert events (built-in "inbox" delivery) or a
--               superadmin announcement; addressed to an organization's admins, members, one user, or everyone
--   inbox_read  per-user read state
--   inbox_mute  alert types a user muted for themselves
CREATE TABLE IF NOT EXISTS notify.alert (
	id          UUID PRIMARY KEY,
	org_id      UUID         NOT NULL,              -- no FK (module boundary); notify.DeleteOrg cleans up
	key         VARCHAR(64)  NOT NULL,              -- the rule, e.g. router.dead_target
	subject     VARCHAR(128) NOT NULL DEFAULT '',   -- what it is about: a router id, a link key, a meter; '' = the organization
	severity    VARCHAR(8)   NOT NULL,
	audience    VARCHAR(16)  NOT NULL,
	user_id     UUID,                               -- audience = user | user_admins
	title       TEXT         NOT NULL,
	body        TEXT         NOT NULL DEFAULT '',
	link        TEXT         NOT NULL DEFAULT '',   -- an in-app route to the fix
	params      JSONB        NOT NULL DEFAULT '{}', -- the message's parameters (the web translates from them)
	raised_at   TIMESTAMPTZ  NOT NULL,              -- when it was (last) raised with a notification
	seen_at     TIMESTAMPTZ  NOT NULL,              -- the last rule run that found the condition
	resolved_at TIMESTAMPTZ,                        -- NULL = open
	CONSTRAINT alert_severity_check CHECK (severity IN ('info', 'warning', 'problem')),
	CONSTRAINT alert_audience_check CHECK (audience IN ('admins', 'members', 'user', 'user_admins')),
	CONSTRAINT alert_user_check CHECK ((audience IN ('user', 'user_admins')) = (user_id IS NOT NULL)),
	CONSTRAINT alert_unique UNIQUE (org_id, key, subject)
);
CREATE INDEX IF NOT EXISTS idx_notify_alert_key ON notify.alert (key);

CREATE TABLE IF NOT EXISTS notify.inbox_item (
	id          UUID PRIMARY KEY,
	org_id      UUID,                               -- NULL = platform-wide (an announcement to everyone)
	audience    VARCHAR(16)  NOT NULL,
	user_id     UUID,                               -- audience = user | user_admins
	severity    VARCHAR(8)   NOT NULL,
	title       VARCHAR(200) NOT NULL,
	body        TEXT         NOT NULL DEFAULT '',
	link        TEXT         NOT NULL DEFAULT '',
	source      VARCHAR(64)  NOT NULL,              -- the alert key, or 'announcement'
	params      JSONB        NOT NULL DEFAULT '{}',
	alert_id    UUID,                               -- the alert this item reports
	event_id    UUID UNIQUE,                        -- the system.alert event it came from (a re-dispatch adds nothing)
	created_at  TIMESTAMPTZ  NOT NULL DEFAULT now(),
	resolved_at TIMESTAMPTZ,                        -- the alert cleared
	CONSTRAINT inbox_item_severity_check CHECK (severity IN ('info', 'warning', 'problem')),
	CONSTRAINT inbox_item_audience_check CHECK (audience IN ('admins', 'members', 'user', 'user_admins', 'everyone')),
	CONSTRAINT inbox_item_user_check CHECK ((audience IN ('user', 'user_admins')) = (user_id IS NOT NULL)),
	-- only announcements have no organization, and only they and personal items may lack one (0065)
	CONSTRAINT inbox_item_org_check CHECK ((audience <> 'everyone' OR org_id IS NULL) AND (audience IN ('everyone', 'user') OR org_id IS NOT NULL))
);
CREATE INDEX IF NOT EXISTS idx_notify_inbox_item_org ON notify.inbox_item (org_id, created_at DESC);
CREATE INDEX IF NOT EXISTS idx_notify_inbox_item_user ON notify.inbox_item (user_id, created_at DESC) WHERE user_id IS NOT NULL;
CREATE INDEX IF NOT EXISTS idx_notify_inbox_item_everyone ON notify.inbox_item (created_at DESC) WHERE org_id IS NULL;
CREATE INDEX IF NOT EXISTS idx_notify_inbox_item_alert ON notify.inbox_item (alert_id) WHERE alert_id IS NOT NULL;
CREATE INDEX IF NOT EXISTS idx_notify_inbox_item_created ON notify.inbox_item (created_at);

CREATE TABLE IF NOT EXISTS notify.inbox_read (
	item_id UUID        NOT NULL REFERENCES notify.inbox_item (id) ON DELETE CASCADE,
	user_id UUID        NOT NULL,
	read_at TIMESTAMPTZ NOT NULL DEFAULT now(),
	PRIMARY KEY (item_id, user_id)
);
CREATE INDEX IF NOT EXISTS idx_notify_inbox_read_user ON notify.inbox_read (user_id);

CREATE TABLE IF NOT EXISTS notify.inbox_mute (
	user_id    UUID        NOT NULL,
	key        VARCHAR(64) NOT NULL,                -- an alert key (inbox_item.source)
	created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
	PRIMARY KEY (user_id, key)
);

-- Every submission of a form page (docs/NOTIFICATIONS.md, "Form submissions"). No IP address is kept.
CREATE TABLE IF NOT EXISTS form_submission (
	id              UUID PRIMARY KEY,
	landing_page_id UUID        NOT NULL REFERENCES landingpage (id) ON DELETE CASCADE,
	organization_id UUID,
	fields          JSONB       NOT NULL,
	event_id        UUID,                 -- the form.submitted event, to show the relay's delivery status
	created_at      TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS idx_form_submission_page ON form_submission (landing_page_id, created_at DESC);
CREATE INDEX IF NOT EXISTS idx_form_submission_org ON form_submission (organization_id);

-- Audit log (docs/AUDIT.md): append-only, partitioned by month; old months are archived and dropped.
CREATE TABLE IF NOT EXISTS audit_log (
	id           UUID         NOT NULL,
	occurred_at  TIMESTAMPTZ  NOT NULL,
	org_id       UUID,                       -- NULL = platform level (sign-ins, superadmin actions, org.deleted)
	org_name     VARCHAR(255),               -- snapshot, so a deleted organization stays recognizable
	actor_kind   VARCHAR(16)  NOT NULL CHECK (actor_kind IN ('user', 'api_token', 'system', 'support', 'anonymous')),
	actor_id     UUID,                       -- the user (also for api_token and support)
	actor_email  VARCHAR(255),               -- snapshot; replaced by 'deleted user #…' after the grace period
	token_id     UUID,                       -- api_token: which token
	token_name   VARCHAR(128),               -- api_token: its name (snapshot)
	actor_system VARCHAR(64),                -- system: the component (billing.renewal, urlrisk, audit, …)
	action       VARCHAR(96)  NOT NULL,      -- dotted name: link.updated, member.added, auth.login.failed, api.post
	object_type  VARCHAR(48),
	object_id    VARCHAR(128),
	object_label VARCHAR(255),               -- snapshot (name, key, email)
	changes      JSONB,                      -- {"field": {"before": …, "after": …}}; secrets redacted
	result       VARCHAR(8)   NOT NULL DEFAULT 'success' CHECK (result IN ('success', 'failure')),
	http_status  SMALLINT,
	route        VARCHAR(160),               -- automatic entries: "PUT /shorturls/:id" (the route template, never the raw path)
	client_ip    INET,
	user_agent   VARCHAR(512),
	request_id   VARCHAR(64),
	PRIMARY KEY (occurred_at, id)
) PARTITION BY RANGE (occurred_at);

-- Keyset paging is on (occurred_at, id) (the primary key); the others serve the per-column filters.
CREATE INDEX IF NOT EXISTS idx_audit_log_org     ON audit_log (org_id, occurred_at, id);
CREATE INDEX IF NOT EXISTS idx_audit_log_actor   ON audit_log (actor_id, occurred_at);
CREATE INDEX IF NOT EXISTS idx_audit_log_action  ON audit_log (action text_pattern_ops, occurred_at);
CREATE INDEX IF NOT EXISTS idx_audit_log_object  ON audit_log (object_type, object_id);
CREATE INDEX IF NOT EXISTS idx_audit_log_ip      ON audit_log (client_ip);
CREATE INDEX IF NOT EXISTS idx_audit_log_request ON audit_log (request_id);

-- audit_ensure_partition creates the partition holding the month of `month` (idempotent, race-safe).
CREATE OR REPLACE FUNCTION audit_ensure_partition(month DATE) RETURNS TEXT AS $$
DECLARE
	start_at DATE := date_trunc('month', month)::DATE;
	name     TEXT := format('audit_log_y%sm%s', to_char(start_at, 'YYYY'), to_char(start_at, 'MM'));
BEGIN
	IF to_regclass(name) IS NULL THEN
		BEGIN
			EXECUTE format('CREATE TABLE IF NOT EXISTS %I PARTITION OF audit_log FOR VALUES FROM (%L) TO (%L)',
				name, start_at::TIMESTAMP AT TIME ZONE 'UTC', (start_at + INTERVAL '1 month')::TIMESTAMP AT TIME ZONE 'UTC');
		EXCEPTION WHEN duplicate_table OR unique_violation THEN
			NULL; -- another session created it first
		END;
	END IF;
	RETURN name;
END;
$$ LANGUAGE plpgsql;

-- audit_ensure_partitions makes sure the current month and the next `ahead` months have partitions.
CREATE OR REPLACE FUNCTION audit_ensure_partitions(ahead INT) RETURNS VOID AS $$
DECLARE
	i INT;
BEGIN
	FOR i IN 0..ahead LOOP
		PERFORM audit_ensure_partition((date_trunc('month', now() AT TIME ZONE 'UTC') + make_interval(months => i))::DATE);
	END LOOP;
END;
$$ LANGUAGE plpgsql;

-- Append-only: rows are never updated or deleted, except by the two privileged maintenance functions below,
-- which raise a transaction-local flag. (Removing a whole month is a partition DROP by the archive job.) This
-- guards against application code and ad-hoc SQL; in production also REVOKE UPDATE, DELETE, TRUNCATE on
-- audit_log from the application role (docs/AUDIT.md).
CREATE OR REPLACE FUNCTION audit_log_append_only() RETURNS TRIGGER AS $$
BEGIN
	IF current_setting('audit.privileged', true) = 'on' THEN
		IF TG_OP = 'DELETE' THEN
			RETURN OLD;
		END IF;
		-- the only allowed update is anonymizing the email snapshots (the actor's, and a user object's label)
		IF (to_jsonb(NEW) - 'actor_email' - 'object_label') = (to_jsonb(OLD) - 'actor_email' - 'object_label') THEN
			RETURN NEW;
		END IF;
	END IF;
	RAISE EXCEPTION 'audit_log is append-only (% refused)', TG_OP USING ERRCODE = 'insufficient_privilege';
END;
$$ LANGUAGE plpgsql;

DROP TRIGGER IF EXISTS audit_log_append_only_trigger ON audit_log;
CREATE TRIGGER audit_log_append_only_trigger BEFORE UPDATE OR DELETE ON audit_log
	FOR EACH ROW EXECUTE FUNCTION audit_log_append_only();

-- audit_purge_org removes a deleted organization's entries from the live partitions (after the grace period).
-- Returns how many rows went. Archived months are not touched (archives are immutable).
CREATE OR REPLACE FUNCTION audit_purge_org(org UUID) RETURNS BIGINT AS $$
DECLARE
	n BIGINT;
BEGIN
	PERFORM set_config('audit.privileged', 'on', true);
	DELETE FROM audit_log WHERE org_id = org;
	GET DIAGNOSTICS n = ROW_COUNT;
	PERFORM set_config('audit.privileged', 'off', true);
	RETURN n;
END;
$$ LANGUAGE plpgsql SECURITY DEFINER;

-- audit_anonymize_user replaces a deleted user's email snapshots with `label` in the live partitions: where
-- they acted, and where they are the object (object_type 'user').
CREATE OR REPLACE FUNCTION audit_anonymize_user(uid UUID, label TEXT) RETURNS BIGINT AS $$
DECLARE
	n BIGINT;
	m BIGINT;
BEGIN
	PERFORM set_config('audit.privileged', 'on', true);
	UPDATE audit_log SET actor_email = label WHERE actor_id = uid AND actor_email IS DISTINCT FROM label;
	GET DIAGNOSTICS n = ROW_COUNT;
	UPDATE audit_log SET object_label = label
	 WHERE object_type = 'user' AND object_id = uid::text AND object_label IS DISTINCT FROM label;
	GET DIAGNOSTICS m = ROW_COUNT;
	n := n + m;
	PERFORM set_config('audit.privileged', 'off', true);
	RETURN n;
END;
$$ LANGUAGE plpgsql SECURITY DEFINER;

SELECT audit_ensure_partitions(2);

-- The archive: one row per written and verified file — the platform file of a month (org_id NULL) and a
-- copy per organization. A month's partition is dropped only after all its files are recorded here.
CREATE TABLE IF NOT EXISTS audit_archive (
	id         UUID         PRIMARY KEY,
	month      DATE         NOT NULL,         -- first day of the month (UTC)
	org_id     UUID,                          -- NULL = the platform file (every entry of the month)
	org_name   VARCHAR(255),
	location   TEXT         NOT NULL,         -- s3://bucket/key or file:///path
	entries    BIGINT       NOT NULL,
	sha256     CHAR(64)     NOT NULL,         -- of the stored (gzip) bytes
	bytes      BIGINT       NOT NULL,
	created_at TIMESTAMPTZ  NOT NULL DEFAULT now()
);
CREATE UNIQUE INDEX IF NOT EXISTS idx_audit_archive_file ON audit_archive (month, COALESCE(org_id, '00000000-0000-0000-0000-000000000000'::UUID));

-- Stored uploads (docs/UPLOADS.md): one row per file an organization stored — page images and custom
-- link-preview images; the organization's storage usage is SUM(bytes), capped by entitlement.storage_mb.
CREATE TABLE IF NOT EXISTS upload (
	store_key       VARCHAR(512) PRIMARY KEY,   -- the object's key in the store, e.g. landingpages/images/<org>/<id>.jpg
	organization_id UUID         NOT NULL REFERENCES organization(id) ON DELETE CASCADE,
	bytes           BIGINT       NOT NULL,      -- the stored size (after an image was shrunk)
	kind            VARCHAR(16)  NOT NULL,      -- image (a page image) | preview (a link's custom preview image)
	created_at      TIMESTAMPTZ  NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS idx_upload_org ON upload (organization_id);

-- Direct-to-S3 uploads not completed yet (docs/UPLOADS.md, "Direct uploads (S3)"): the browser PUTs the file
-- to uploads/staging/ with a presigned URL, then POST /uploads/:id/complete consumes the row (once, same
-- organization, before expires_at).
CREATE TABLE IF NOT EXISTS upload_pending (
	id              UUID         PRIMARY KEY,
	organization_id UUID         NOT NULL REFERENCES organization(id) ON DELETE CASCADE,
	customer_id     UUID,                       -- who started it (informational)
	purpose         VARCHAR(32)  NOT NULL,      -- image | preview | … (httpapi upload purposes)
	ref             VARCHAR(255) NOT NULL DEFAULT '', -- what the purpose needs besides the file, e.g. the link of a preview image
	store_key       VARCHAR(512) NOT NULL,      -- uploads/staging/<org>/<id>
	filename        VARCHAR(255) NOT NULL,
	content_type    VARCHAR(255) NOT NULL,
	bytes           BIGINT       NOT NULL,      -- the declared size (signed into the presigned PUT)
	expires_at      TIMESTAMPTZ  NOT NULL,
	created_at      TIMESTAMPTZ  NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS idx_upload_pending_expires ON upload_pending (expires_at);
CREATE INDEX IF NOT EXISTS idx_upload_pending_org ON upload_pending (organization_id);

-- Referral bonus (docs/REFERRALS.md; migration 0051): email normalization, additive entitlement grants,
-- referrals, referral links and the global bonus formula.
-- 1. email normalization ------------------------------------------------------------------------------
-- Mirrored by shared/service/referral/emailnorm.go (a test asserts both agree):
--   trim + lowercase; googlemail.com -> gmail.com; drop everything from the first '+' in the local part
--   (every domain); drop dots in the local part for gmail.com only.
CREATE OR REPLACE FUNCTION email_normalize(e TEXT) RETURNS TEXT LANGUAGE plpgsql IMMUTABLE AS $$
DECLARE
	s   TEXT;
	at  INT;
	loc TEXT;
	dom TEXT;
BEGIN
	IF e IS NULL THEN
		RETURN NULL;
	END IF;
	s := lower(btrim(e));
	IF position('@' IN s) = 0 THEN
		RETURN s;
	END IF;
	at := length(s) - position('@' IN reverse(s)) + 1; -- the last '@'
	loc := substr(s, 1, at - 1);
	dom := substr(s, at + 1);
	IF dom = 'googlemail.com' THEN
		dom := 'gmail.com';
	END IF;
	IF position('+' IN loc) > 0 THEN
		loc := substr(loc, 1, position('+' IN loc) - 1);
	END IF;
	IF dom = 'gmail.com' THEN
		loc := replace(loc, '.', '');
	END IF;
	RETURN loc || '@' || dom;
END $$;

ALTER TABLE customer ADD COLUMN IF NOT EXISTS email_norm VARCHAR(255);

CREATE OR REPLACE FUNCTION customer_email_norm() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
	NEW.email_norm := email_normalize(NEW.email);
	RETURN NEW;
END $$;
DROP TRIGGER IF EXISTS trg_customer_email_norm ON customer;
CREATE TRIGGER trg_customer_email_norm BEFORE INSERT OR UPDATE OF email ON customer
	FOR EACH ROW EXECUTE FUNCTION customer_email_norm();

UPDATE customer SET email_norm = email_normalize(email) WHERE email_norm IS DISTINCT FROM email_normalize(email);
CREATE INDEX IF NOT EXISTS idx_customer_email_norm ON customer (email_norm);

-- 2. additive grants ----------------------------------------------------------------------------------
CREATE TABLE IF NOT EXISTS entitlement_grant (
	id          UUID PRIMARY KEY,
	org_id      UUID NOT NULL REFERENCES organization(id) ON DELETE CASCADE,
	feature     VARCHAR(64) NOT NULL,     -- entitlement column: max_short_urls, custom_keys, …
	delta       INT,                      -- numeric capabilities: the added amount (> 0)
	flag        BOOLEAN,                  -- boolean capabilities: true = granted
	source_kind VARCHAR(20) NOT NULL CHECK (source_kind IN ('referral', 'referral_milestone', 'referral_step', 'referral_boost', 'referral_contest', 'superadmin')),
	source_id   UUID,                     -- referral.id; NULL for milestones, steps, the step bonus and superadmin grants
	status      VARCHAR(10) NOT NULL CHECK (status IN ('active', 'suspended', 'ended', 'revoked')),
	valid_until TIMESTAMPTZ,              -- NULL = while the source holds (superadmin grants may expire)
	note        TEXT,                     -- superadmin only, never shown to the customer
	created_by  UUID,
	created_at  TIMESTAMPTZ NOT NULL DEFAULT now(),
	updated_at  TIMESTAMPTZ NOT NULL DEFAULT now(),
	CHECK ((delta IS NULL) <> (flag IS NULL))
);
CREATE INDEX IF NOT EXISTS idx_entitlement_grant_org ON entitlement_grant (org_id) WHERE status = 'active';
-- one grant row per referral and feature (recomputed in place), one milestone row per org and feature
CREATE UNIQUE INDEX IF NOT EXISTS idx_entitlement_grant_referral ON entitlement_grant (source_id, feature) WHERE source_kind = 'referral';
CREATE UNIQUE INDEX IF NOT EXISTS idx_entitlement_grant_milestone ON entitlement_grant (org_id, feature) WHERE source_kind = 'referral_milestone';
-- 0059: per-referral steps and the step bonus, one row per org, feature and kind
CREATE UNIQUE INDEX IF NOT EXISTS idx_entitlement_grant_org_kind ON entitlement_grant (org_id, feature, source_kind)
	WHERE source_kind IN ('referral_step', 'referral_boost');

-- 3. referrals ----------------------------------------------------------------------------------------
CREATE TABLE IF NOT EXISTS referral (
	id                 UUID PRIMARY KEY,
	referrer_id        UUID REFERENCES customer(id) ON DELETE SET NULL,      -- history survives
	bonus_org_id       UUID REFERENCES organization(id) ON DELETE SET NULL,
	source             VARCHAR(8) NOT NULL CHECK (source IN ('invite', 'link')),
	token              VARCHAR(32),               -- the platform invite (sealed_context) it came from
	invitee_email      VARCHAR(255),              -- as typed (invite) or as signed up (link)
	invitee_email_norm VARCHAR(255),
	invitee_id         UUID UNIQUE REFERENCES customer(id) ON DELETE SET NULL, -- one referral per invitee, ever
	status             VARCHAR(12) NOT NULL CHECK (status IN ('invited', 'signed_up', 'on_hold', 'active', 'waiting',
	                       'suspended', 'ended', 'not_eligible', 'revoked', 'expired', 'canceled')),
	reason             VARCHAR(32),               -- not_eligible / revoked / review / … (see docs)
	paying_org_id      UUID,                      -- no FK: history
	first_payment_id   UUID,
	currency           VARCHAR(3),                -- of the paying subscription
	counted_minor      BIGINT,                    -- the monthly-equivalent payment the bonus was last computed from
	pending_notice     VARCHAR(24),               -- an email to the referrer not sent yet
	signed_up_at TIMESTAMPTZ, qualified_at TIMESTAMPTZ, hold_until TIMESTAMPTZ,
	activated_at TIMESTAMPTZ, suspended_at TIMESTAMPTZ, ended_at TIMESTAMPTZ,
	created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
	updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS idx_referral_bonus_org ON referral (bonus_org_id, status);
CREATE INDEX IF NOT EXISTS idx_referral_referrer ON referral (referrer_id, created_at DESC);
CREATE INDEX IF NOT EXISTS idx_referral_paying_org ON referral (paying_org_id) WHERE paying_org_id IS NOT NULL;
CREATE INDEX IF NOT EXISTS idx_referral_email_norm ON referral (invitee_email_norm);
CREATE INDEX IF NOT EXISTS idx_referral_due ON referral (hold_until) WHERE status = 'on_hold';

-- 4. referral links -----------------------------------------------------------------------------------
CREATE TABLE IF NOT EXISTS referral_link (
	customer_id  UUID PRIMARY KEY REFERENCES customer(id) ON DELETE CASCADE,
	code         VARCHAR(16) NOT NULL UNIQUE,
	bonus_org_id UUID REFERENCES organization(id) ON DELETE SET NULL,
	short_key    VARCHAR(64),                  -- the lnk.by short link pointing at the sign-up URL, if made
	created_at   TIMESTAMPTZ NOT NULL DEFAULT now(),
	updated_at   TIMESTAMPTZ NOT NULL DEFAULT now()
);

-- 5. the bonus formula --------------------------------------------------------------------------------
-- rates: units per 100 major currency units of the invitee's monthly-equivalent payment, per currency.
-- maxCounted: the per-referral cap — at most this monthly-equivalent payment (minor units) is counted.
-- milestones: boolean feature -> granted while the bonus org has >= N active referrals (0 = off).
-- ceiling: read-time safety net, the most referral bonus per numeric feature an organization may have.
CREATE TABLE IF NOT EXISTS referral_config (
	id         VARCHAR(16) PRIMARY KEY,
	config     JSONB NOT NULL,
	updated_by UUID,
	updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
-- perReferrals: numeric feature -> +1 for every N active referrals (0 = off).
-- stepBonus: +percent on the rate-based bonus for every `every` active referrals (maxSteps 0 = no own limit).
-- perReferralUnits: numeric feature -> units per step (default 1), e.g. +50 assistant questions a month for
-- every 10 active referrals.
-- 0059: every limited capability earnable and the step bonus; 0064: AI assistant questions per 10 friends
-- 0069: +1 monitored host per paying friend (docs/LINK_HEALTH.md)
-- (0057/0059/0064/0069 replace older seeds where a superadmin never saved the formula).
INSERT INTO referral_config (id, config) VALUES ('default', '{
	"maxReferrals": 10,
	"holdDays": 30,
	"rates": {"USD": {"max_short_urls": 1000, "max_landing_pages": 30, "max_campaigns": 10,
	                  "max_routers": 5, "max_notification_subscriptions": 2, "storage_mb": 500}},
	"maxCounted": {"USD": 10000},
	"milestones": {"custom_keys": 3, "link_passwords": 10, "custom_qr": 10, "qr_stats": 10},
	"perReferrals": {"max_api_tokens": 10, "max_brand_protections": 10, "max_seats": 10, "assistant_questions_monthly": 10, "max_monitored_hosts": 1},
	"perReferralUnits": {"assistant_questions_monthly": 50},
	"stepBonus": {"every": 10, "percent": 25, "maxSteps": 0},
	"ceiling": {"max_short_urls": 20000, "max_landing_pages": 500, "max_campaigns": 150,
	            "max_routers": 75, "max_notification_subscriptions": 30, "storage_mb": 7500,
	            "max_api_tokens": 5, "max_brand_protections": 5, "max_seats": 5, "assistant_questions_monthly": 50,
	            "max_monitored_hosts": 10}
}') ON CONFLICT (id) DO NOTHING;


-- 6. contests (0060, docs/REFERRAL_CONTESTS.md): confirmed_at/country on referrals, announcement consent,
-- the 'referral_contest' prize grant, closed contests and their ranking.
ALTER TABLE referral ADD COLUMN IF NOT EXISTS confirmed_at TIMESTAMPTZ;
ALTER TABLE referral ADD COLUMN IF NOT EXISTS confirmed_country CHAR(2);
CREATE INDEX IF NOT EXISTS idx_referral_confirmed ON referral (confirmed_at) WHERE confirmed_at IS NOT NULL;

ALTER TABLE organization ADD COLUMN IF NOT EXISTS contest_announce VARCHAR(12);
ALTER TABLE organization ADD COLUMN IF NOT EXISTS contest_person_name VARCHAR(100);
ALTER TABLE organization ADD COLUMN IF NOT EXISTS contest_display_name VARCHAR(40);
ALTER TABLE organization DROP CONSTRAINT IF EXISTS organization_contest_announce_check;
ALTER TABLE organization ADD CONSTRAINT organization_contest_announce_check
	CHECK (contest_announce IN ('person', 'organization', 'nickname', 'anonymous'));

ALTER TABLE entitlement_grant DROP CONSTRAINT IF EXISTS entitlement_grant_source_kind_check;
ALTER TABLE entitlement_grant ADD CONSTRAINT entitlement_grant_source_kind_check
	CHECK (source_kind IN ('referral', 'referral_milestone', 'referral_step', 'referral_boost', 'referral_contest', 'superadmin'));
CREATE UNIQUE INDEX IF NOT EXISTS idx_entitlement_grant_contest ON entitlement_grant (org_id, feature) WHERE source_kind = 'referral_contest';

CREATE TABLE IF NOT EXISTS referral_contest (
	id          UUID PRIMARY KEY,
	period      VARCHAR(5) NOT NULL CHECK (period IN ('month', 'year')),
	starts_at   TIMESTAMPTZ NOT NULL,
	ends_at     TIMESTAMPTZ NOT NULL,
	scope       VARCHAR(8) NOT NULL CHECK (scope IN ('overall', 'country')),
	country     CHAR(2) NOT NULL DEFAULT '',     -- '' for scope = overall
	status      VARCHAR(10) NOT NULL CHECK (status IN ('proposed', 'approved', 'rejected')),
	config      JSONB NOT NULL,                   -- the rules applied at the close (frozen)
	currency    VARCHAR(3) NOT NULL DEFAULT '',   -- tie-break 2 compares amounts paid in it
	test        BOOLEAN NOT NULL DEFAULT false,   -- closed early by "close period now (test)"
	closed_at   TIMESTAMPTZ NOT NULL,
	decided_by  UUID,
	decided_at  TIMESTAMPTZ,
	notified_at TIMESTAMPTZ,                      -- superadmins told the results are ready
	vacant_places INT[] NOT NULL DEFAULT '{}',    -- places whose prize a revocation after the close took away and nobody got (re-award off)
	UNIQUE (period, starts_at, scope, country)
);

CREATE TABLE IF NOT EXISTS referral_contest_entry (
	contest_id       UUID NOT NULL REFERENCES referral_contest(id) ON DELETE CASCADE,
	org_id           UUID NOT NULL REFERENCES organization(id) ON DELETE CASCADE,
	country          CHAR(2) NOT NULL DEFAULT '',  -- frozen: the country of the first confirmed referral in the period
	qualified        INT NOT NULL,
	amount_minor     BIGINT NOT NULL DEFAULT 0,    -- paid in the contest currency only
	mixed            BOOLEAN NOT NULL DEFAULT false, -- some referrals paid in another currency
	last_at          TIMESTAMPTZ,
	rank             INT NOT NULL,
	flags            TEXT[] NOT NULL DEFAULT '{}',
	prize_multiplier NUMERIC(4,2),
	prize_place      INT,                          -- the place the prize is for (the rank at the award; may differ from rank after a re-rank)
	prize_status     VARCHAR(10) CHECK (prize_status IN ('pending', 'active', 'revoked', 'rejected')),
	prize_from       TIMESTAMPTZ,
	prize_until      TIMESTAMPTZ,
	notified_at      TIMESTAMPTZ,                  -- the winner email was sent
	PRIMARY KEY (contest_id, org_id)
);
CREATE INDEX IF NOT EXISTS idx_referral_contest_entry_org ON referral_contest_entry (org_id);

-- Requests (migration 0065, docs/REQUESTS.md), owned by shared/service/requests.
--   request          one request: type, who decides, status, the type's payload and what Approve did
--   request_comment  its thread: comments of both sides, the decision note, system notes
CREATE TABLE IF NOT EXISTS request (
	id           UUID PRIMARY KEY,
	org_id       UUID REFERENCES organization(id) ON DELETE CASCADE, -- NULL only for an appeal of a blocked account
	type         VARCHAR(32)  NOT NULL,              -- more_capacity | custom_plan | blocked_appeal | …
	decider      VARCHAR(16)  NOT NULL,              -- org_admins | superadmins
	status       VARCHAR(16)  NOT NULL DEFAULT 'pending',
	requester_id UUID REFERENCES customer(id) ON DELETE SET NULL,
	title        VARCHAR(200) NOT NULL,              -- a one-line summary made by the type
	payload      JSONB        NOT NULL DEFAULT '{}', -- the type's own shape
	dedup_key    VARCHAR(300) NOT NULL DEFAULT '',   -- one pending request per requester × type × key
	result       JSONB,                              -- what Approve did
	parent_id    UUID REFERENCES request(id) ON DELETE SET NULL, -- forwarded from
	decided_by   UUID REFERENCES customer(id) ON DELETE SET NULL,
	decided_at   TIMESTAMPTZ,
	expires_at   TIMESTAMPTZ,                        -- a pending request expires then
	closed_at    TIMESTAMPTZ,                        -- approved, rejected, withdrawn or expired
	created_at   TIMESTAMPTZ  NOT NULL DEFAULT now(),
	updated_at   TIMESTAMPTZ  NOT NULL DEFAULT now(),
	CONSTRAINT request_status_check CHECK (status IN ('pending', 'approved', 'rejected', 'withdrawn', 'expired')),
	CONSTRAINT request_decider_check CHECK (decider IN ('org_admins', 'superadmins')),
	CONSTRAINT request_org_check CHECK (org_id IS NOT NULL OR decider = 'superadmins'),
	CONSTRAINT request_closed_check CHECK ((status = 'pending') = (closed_at IS NULL))
);
CREATE INDEX IF NOT EXISTS idx_request_requester ON request (requester_id, created_at DESC);
CREATE INDEX IF NOT EXISTS idx_request_org ON request (org_id, status, created_at DESC);
CREATE INDEX IF NOT EXISTS idx_request_superadmins ON request (status, created_at DESC) WHERE decider = 'superadmins';
CREATE INDEX IF NOT EXISTS idx_request_expires ON request (expires_at) WHERE status = 'pending';
CREATE INDEX IF NOT EXISTS idx_request_closed ON request (closed_at) WHERE closed_at IS NOT NULL;
CREATE INDEX IF NOT EXISTS idx_request_parent ON request (parent_id) WHERE parent_id IS NOT NULL;

CREATE TABLE IF NOT EXISTS request_comment (
	id         UUID PRIMARY KEY,
	request_id UUID        NOT NULL REFERENCES request(id) ON DELETE CASCADE,
	author_id  UUID REFERENCES customer(id) ON DELETE SET NULL, -- NULL = the system (or a deleted user)
	kind       VARCHAR(16) NOT NULL DEFAULT 'comment',
	body       TEXT        NOT NULL,
	created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
	CONSTRAINT request_comment_kind_check CHECK (kind IN ('comment', 'decision', 'system')),
	CONSTRAINT request_comment_body_check CHECK (char_length(body) BETWEEN 1 AND 2000)
);
CREATE INDEX IF NOT EXISTS idx_request_comment_request ON request_comment (request_id, created_at);

-- 7. AI assistant ("Ask lnk.by", docs/HELP_ASSISTANT.md) ----------------------------------------------------
-- Questions asked per organization and calendar month (UTC), against entitlement.assistant_questions_monthly.
-- Only the count is stored: no question, answer or transcript is kept on the server.
CREATE TABLE IF NOT EXISTS assistant_usage (
	organization_id UUID NOT NULL REFERENCES organization(id) ON DELETE CASCADE,
	month           DATE NOT NULL,              -- the first day of the month, UTC
	questions       INT  NOT NULL DEFAULT 0 CHECK (questions >= 0),
	updated_at      TIMESTAMPTZ NOT NULL DEFAULT now(),
	PRIMARY KEY (organization_id, month)
);

-- 8. Conversion tracking (migration 0068, docs/CONVERSIONS.md) ----------------------------------------------------------------------------------------
-- One row per lead, sale or refund. Not partitioned: conversions are a small fraction of clicks, and the
-- per-organization dedupe key must be UNIQUE across all time (a partitioned table can only enforce
-- uniqueness that includes the partition key). The credited click's breakdown values are copied in, so
-- reports don't depend on click_event's retention.
CREATE TABLE IF NOT EXISTS conversion_event (
	id         UUID PRIMARY KEY,
	org_id     UUID        NOT NULL REFERENCES organization(id) ON DELETE CASCADE,
	type       VARCHAR(6)  NOT NULL CONSTRAINT conversion_event_type_check CHECK (type IN ('lead', 'sale', 'refund')),
	event_name VARCHAR(64) NOT NULL,
	ts         TIMESTAMPTZ NOT NULL,                 -- when it happened (the caller's timestamp, else receipt)
	-- the credited click; all NULL = not attributed (no click in the window). key loses its link when the
	-- link is deleted (the revenue stays, unattributed).
	key        VARCHAR(32) REFERENCES shorturl(key) ON DELETE SET NULL,
	click_id   BIGINT,
	click_ts   TIMESTAMPTZ,
	country    VARCHAR(8),
	device     VARCHAR(8),
	qr         VARCHAR(64),
	customer   BYTEA,                                -- SHA-256 of org id + the external customer id; never the id itself
	amount     BIGINT,                               -- minor units; sale >= 0, refund <= 0, lead NULL
	currency   CHAR(3),                              -- ISO 4217, upper case
	invoice_id VARCHAR(128),
	refund_of  UUID REFERENCES conversion_event(id) ON DELETE CASCADE,
	dedupe_key VARCHAR(200) NOT NULL,                -- sale:<invoice>, refund:<invoice>:<refund id>, lead:<event>:<customer|click>
	source     VARCHAR(7)  NOT NULL CONSTRAINT conversion_event_source_check CHECK (source IN ('server', 'browser')),
	verified   BOOLEAN     NOT NULL,                 -- server = true (API token), browser = false (publishable key)
	created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
	CONSTRAINT conversion_event_dedupe UNIQUE (org_id, dedupe_key),
	CONSTRAINT conversion_event_amount_check CHECK (
		(type = 'lead' AND amount IS NULL AND currency IS NULL)
		OR (type = 'sale' AND amount >= 0 AND currency IS NOT NULL)
		OR (type = 'refund' AND amount <= 0 AND currency IS NOT NULL AND refund_of IS NOT NULL))
);
CREATE INDEX IF NOT EXISTS idx_conversion_event_org ON conversion_event (org_id, ts);
CREATE INDEX IF NOT EXISTS idx_conversion_event_key ON conversion_event (key, ts) WHERE key IS NOT NULL;
CREATE INDEX IF NOT EXISTS idx_conversion_event_refund_of ON conversion_event (refund_of) WHERE refund_of IS NOT NULL;

-- A customer (per organization) and the clicks attributed to them: the first and the latest click a lead
-- or sale carried. A later sale without a click id is credited to one of them (the org's model).
CREATE TABLE IF NOT EXISTS conversion_customer (
	org_id         UUID        NOT NULL REFERENCES organization(id) ON DELETE CASCADE,
	customer       BYTEA       NOT NULL,
	first_click_id BIGINT      NOT NULL,
	first_click_ts TIMESTAMPTZ NOT NULL,
	first_key      VARCHAR(32) NOT NULL,
	last_click_id  BIGINT      NOT NULL,
	last_click_ts  TIMESTAMPTZ NOT NULL,
	last_key       VARCHAR(32) NOT NULL,
	lead_at        TIMESTAMPTZ,                      -- the first lead (time to lead = lead_at - first_click_ts)
	created_at     TIMESTAMPTZ NOT NULL DEFAULT now(),
	updated_at     TIMESTAMPTZ NOT NULL DEFAULT now(),
	PRIMARY KEY (org_id, customer)
);

-- Conversions recorded per organization and calendar month (UTC), against entitlement.conversions_monthly.
CREATE TABLE IF NOT EXISTS conversion_usage (
	organization_id UUID NOT NULL REFERENCES organization(id) ON DELETE CASCADE,
	month           DATE NOT NULL,                   -- the first day of the month, UTC
	conversions     INT  NOT NULL DEFAULT 0 CHECK (conversions >= 0),
	updated_at      TIMESTAMPTZ NOT NULL DEFAULT now(),
	PRIMARY KEY (organization_id, month)
);

-- Publishable keys for the browser script (lnkby.js). Public by design (they sit in the page's HTML), so
-- stored as is; a key only works from its allowed origins and only records unverified conversions.
CREATE TABLE IF NOT EXISTS conversion_key (
	id              UUID PRIMARY KEY,
	org_id          UUID         NOT NULL REFERENCES organization(id) ON DELETE CASCADE,
	name            VARCHAR(128) NOT NULL DEFAULT '',
	key             VARCHAR(64)  NOT NULL UNIQUE,    -- lnkpk_ + 24 base-62 characters
	allowed_origins TEXT[]       NOT NULL DEFAULT '{}', -- scheme://host[:port], exact match
	created_by      UUID REFERENCES customer(id) ON DELETE SET NULL,
	created_at      TIMESTAMPTZ  NOT NULL DEFAULT now(),
	last_used_at    TIMESTAMPTZ,
	expires_at      TIMESTAMPTZ,                     -- set by a rotation: the old key keeps working until then
	revoked_at      TIMESTAMPTZ
);
CREATE INDEX IF NOT EXISTS idx_conversion_key_org ON conversion_key (org_id);

-- Link health monitoring and failover (0069, docs/LINK_HEALTH.md).
--   link_failover    per link: ordered backup URLs and the "temporarily unavailable" page switch (user-set)
--   health_host_sub  an organization's monitored hosts (its slots); active = false when over its quota
--   health_target    one row per checked host (its root URL) or URL for the whole platform; claimed by the checker
--   health_link      the monitored links and why (own slot, gift, house) — derived by the reconciler
--   health_gift      organizations monitored for free by another organization's slot; stopped_at when it ended
CREATE INDEX IF NOT EXISTS idx_shorturl_target_host ON shorturl (target_host) WHERE status = 'active';

CREATE TABLE IF NOT EXISTS link_failover (
	key              VARCHAR(32) PRIMARY KEY REFERENCES shorturl(key) ON DELETE CASCADE,
	backups          TEXT[]      NOT NULL DEFAULT '{}',
	unavailable_page BOOLEAN     NOT NULL DEFAULT false,
	updated_by       UUID,
	updated_at       TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE TABLE IF NOT EXISTS health_host_sub (
	organization_id UUID        NOT NULL REFERENCES organization(id) ON DELETE CASCADE,
	host            TEXT        NOT NULL,
	created_by      UUID,
	created_at      TIMESTAMPTZ NOT NULL DEFAULT now(),
	active          BOOLEAN     NOT NULL DEFAULT true,
	PRIMARY KEY (organization_id, host)
);
CREATE INDEX IF NOT EXISTS idx_health_host_sub_host ON health_host_sub (host);

CREATE TABLE IF NOT EXISTS health_target (
	id               BIGSERIAL PRIMARY KEY,
	kind             VARCHAR(4)  NOT NULL CHECK (kind IN ('host', 'url')),
	host             TEXT        NOT NULL,
	url              TEXT        NOT NULL,
	interval_seconds INT         NOT NULL CHECK (interval_seconds > 0),
	next_check_at    TIMESTAMPTZ NOT NULL DEFAULT now(),
	claimed_by       TEXT,
	claimed_at       TIMESTAMPTZ,
	state            VARCHAR(12) NOT NULL DEFAULT 'unknown' CHECK (state IN ('unknown', 'up', 'down', 'unverifiable')),
	cause            VARCHAR(12) NOT NULL DEFAULT '',
	last_status      INT         NOT NULL DEFAULT 0,
	last_error       TEXT        NOT NULL DEFAULT '',
	last_cause       VARCHAR(12) NOT NULL DEFAULT '',
	last_checked_at  TIMESTAMPTZ,
	last_change_at   TIMESTAMPTZ,
	fails            INT         NOT NULL DEFAULT 0,
	oks              INT         NOT NULL DEFAULT 0,
	chain            JSONB       NOT NULL DEFAULT '[]',
	elapsed_ms       INT         NOT NULL DEFAULT 0,
	on_house         BOOLEAN     NOT NULL DEFAULT false,
	created_at       TIMESTAMPTZ NOT NULL DEFAULT now(),
	UNIQUE (kind, url)
);
CREATE INDEX IF NOT EXISTS idx_health_target_due ON health_target (next_check_at);
CREATE INDEX IF NOT EXISTS idx_health_target_host ON health_target (host);

CREATE TABLE IF NOT EXISTS health_link (
	key             VARCHAR(32) PRIMARY KEY REFERENCES shorturl(key) ON DELETE CASCADE,
	organization_id UUID        NOT NULL REFERENCES organization(id) ON DELETE CASCADE,
	host            TEXT        NOT NULL,
	coverage        VARCHAR(5)  NOT NULL CHECK (coverage IN ('own', 'gift', 'house')),
	status          VARCHAR(12) NOT NULL DEFAULT 'unknown' CHECK (status IN ('unknown', 'up', 'down', 'unverifiable')),
	cause           VARCHAR(12) NOT NULL DEFAULT '',        -- why it is down / unverifiable
	changed_at      TIMESTAMPTZ,                            -- the last status change
	updated_at      TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS idx_health_link_org ON health_link (organization_id);
CREATE INDEX IF NOT EXISTS idx_health_link_host ON health_link (host);

CREATE TABLE IF NOT EXISTS health_gift (
	organization_id UUID        NOT NULL REFERENCES organization(id) ON DELETE CASCADE,
	host            TEXT        NOT NULL,
	since           TIMESTAMPTZ NOT NULL DEFAULT now(),
	stopped_at      TIMESTAMPTZ,
	PRIMARY KEY (organization_id, host)
);

DROP TABLE IF EXISTS audit_archive;
DROP TABLE IF EXISTS audit_log CASCADE;
DROP FUNCTION IF EXISTS audit_purge_org(UUID);
DROP FUNCTION IF EXISTS audit_anonymize_user(UUID, TEXT);
DROP FUNCTION IF EXISTS audit_ensure_partitions(INT);
DROP FUNCTION IF EXISTS audit_ensure_partition(DATE);
DROP FUNCTION IF EXISTS audit_log_append_only();

DROP SCHEMA IF EXISTS notify CASCADE;
DROP TABLE IF EXISTS form_submission;
DROP TABLE IF EXISTS billing_fake_decline;
DROP TABLE IF EXISTS payment;
DROP TABLE IF EXISTS subscription;
DROP TABLE IF EXISTS feature_price;
DROP TABLE IF EXISTS feature_option;
DROP TABLE IF EXISTS plan_price;

DROP INDEX IF EXISTS idx_api_token_org;
DROP TABLE IF EXISTS api_token;
DROP TABLE IF EXISTS qr_code;

DROP TABLE IF EXISTS click_dim_hourly;

DROP TABLE IF EXISTS click_dim_daily;

DROP TABLE IF EXISTS bot_hourly_count;

DROP INDEX IF EXISTS idx_sealed_context_org;

DROP INDEX IF EXISTS idx_membership_customer;

DROP INDEX IF EXISTS idx_membership_org;

DROP INDEX IF EXISTS idx_campaign_customer;

DROP INDEX IF EXISTS idx_campaign_org;

DROP INDEX IF EXISTS idx_shorturl_customer;

DROP INDEX IF EXISTS idx_shorturl_org;

DROP INDEX IF EXISTS idx_shorturl_campaign;

DROP INDEX IF EXISTS idx_landingpage_org;

DROP INDEX IF EXISTS idx_landingpage_customer;

DROP TABLE IF EXISTS sealed_context;

DROP TABLE IF EXISTS shorturl;

DROP TABLE IF EXISTS landingpage;

DROP TABLE IF EXISTS campaign;

DROP TABLE IF EXISTS membership;

DROP TABLE IF EXISTS platform_role;

DROP TABLE IF EXISTS customer;

DROP TABLE IF EXISTS organization;

DROP INDEX IF EXISTS idx_entitlement_parent;

DROP TABLE IF EXISTS entitlement;

DROP TABLE IF EXISTS plan;
DROP SEQUENCE IF EXISTS plan_id_seq;

DROP TABLE IF EXISTS total_count;

DROP TABLE IF EXISTS daily_count;

DROP TABLE IF EXISTS hourly_count;

DROP TABLE IF EXISTS useragent_count;

DROP TABLE IF EXISTS country_count;

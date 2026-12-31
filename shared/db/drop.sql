-- Tables that reference shorturl, customer or organization go first.
DROP TABLE IF EXISTS router_branch;
DROP TABLE IF EXISTS router CASCADE; -- shorturl and landingpage reference it and it references shorturl: CASCADE drops only those FKs
DROP TABLE IF EXISTS shorturl_qr;
DROP TABLE IF EXISTS link_preview_override;
DROP TABLE IF EXISTS link_preview;
DROP TABLE IF EXISTS protected_entry;
DROP TABLE IF EXISTS url_verdict;
DROP TABLE IF EXISTS login_code;
DROP TABLE IF EXISTS auth_identity;
DROP TABLE IF EXISTS platform_setting;
DROP TABLE IF EXISTS conversion_key;
DROP TABLE IF EXISTS conversion_usage;
DROP TABLE IF EXISTS conversion_customer;
DROP TABLE IF EXISTS conversion_event;
DROP TABLE IF EXISTS health_gift;
DROP TABLE IF EXISTS health_link;
DROP TABLE IF EXISTS health_target;
DROP TABLE IF EXISTS health_host_sub;
DROP TABLE IF EXISTS link_failover;
DROP TABLE IF EXISTS assistant_usage;
DROP TABLE IF EXISTS blocked_event;
DROP TABLE IF EXISTS blocked_attempt;
DROP TABLE IF EXISTS fraud_daily; -- replaced by blocked_event (0061); still dropped for databases from before it
DROP TABLE IF EXISTS referral_contest_entry;
DROP TABLE IF EXISTS referral_contest;
DROP TABLE IF EXISTS request_comment;
DROP TABLE IF EXISTS request;
DROP TABLE IF EXISTS referral_config;
DROP TABLE IF EXISTS referral_link;
DROP TABLE IF EXISTS referral;
DROP TABLE IF EXISTS entitlement_grant;
DROP FUNCTION IF EXISTS customer_email_norm() CASCADE;
DROP FUNCTION IF EXISTS email_normalize(TEXT);
DROP TABLE IF EXISTS upload_pending;
DROP TABLE IF EXISTS upload;
DROP TABLE IF EXISTS visitor_secret;
DROP TABLE IF EXISTS click_archive;
DROP TABLE IF EXISTS click_event CASCADE;
DROP TABLE IF EXISTS exit_event CASCADE;
DROP FUNCTION IF EXISTS flow_source_exit_events() CASCADE;
DROP FUNCTION IF EXISTS click_ensure_partitions(INT);
DROP FUNCTION IF EXISTS click_ensure_partition(DATE);
DROP FUNCTION IF EXISTS shorturl_click_events() CASCADE;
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
DROP FUNCTION IF EXISTS set_updated_at();

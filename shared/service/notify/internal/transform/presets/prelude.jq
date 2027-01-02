# Helpers available to every transform (preset or custom). The input is the event envelope.

# lnk_trunc(n): cut a string to n characters, ending with "…" when cut
def lnk_trunc(n): if type == "string" and length > n then .[:n-1] + "…" else . end;

# lnk_text: any value as display text (lists joined with ", ")
def lnk_text: if type == "array" then map(lnk_text) | join(", ") elif type == "string" then . elif . == null then "" else tojson end;

# lnk_slack: escape text for Slack mrkdwn
def lnk_slack: gsub("&"; "&amp;") | gsub("<"; "&lt;") | gsub(">"; "&gt;");

# lnk_period: the words for a limit period
def lnk_period: {"total": "total", "day": "daily", "hour": "hourly"}[.] // .;

# lnk_action: the words for an org.activity action ("member.role_changed" → "Member role changed")
def lnk_action:
  { "member.added": "Member added", "member.removed": "Member removed", "member.left": "Member left",
    "member.role_changed": "Member role changed", "member.invited": "Member invited",
    "member.invite_sent": "Invitation sent", "member.invite_canceled": "Invitation canceled",
    "member.entitlements_changed": "Member limits changed",
    "api_token.created": "API token created", "api_token.revoked": "API token revoked",
    "org.status_changed": "Organization status changed", "org.settings_changed": "Organization settings changed",
    "org.entitlements_changed": "Organization limits changed", "org.content_moved": "Content moved",
    "plan.changed": "Plan changed", "subscription.canceled": "Subscription canceled",
    "subscription.resumed": "Subscription resumed", "subscription.renewal_failed": "Renewal failed" }[.]
  // (gsub("[._]"; " ") | (.[:1] | ascii_upcase) + .[1:]);

# lnk_click: one click as a short line
def lnk_click:
  [ (.shortUrl // .key),
    (if (.country // "") != "" then .country else null end),
    (if (.device // "") != "" then .device else null end),
    (if .qr != null then "QR " + (if .qr == "" then "(default)" else .qr end) else null end),
    (if (.utmSource // "") != "" then "utm_source=" + .utmSource else null end),
    (if (.referrer // "") != "" then "from " + .referrer else null end)
  ] | map(select(. != null)) | join(" · ");

# lnk_message: the human-readable message of an event — {icon, title, text, url, fields: [{name, value}]}.
# Every chat preset formats this; English only for now.
def lnk_message:
  if .type == "form.submitted" then
    { icon: "📝",
      title: "New submission on \(.data.page.name)",
      url: .data.page.url,
      fields: [ .data.submission.fields // {} | to_entries[] | {name: .key, value: (.value | lnk_text)} ] }
  elif .type == "link.created" then
    { icon: "🔗",
      title: "Link \(.data.link.shortUrl) created → \(.data.link.target)",
      url: .data.link.shortUrl,
      fields: ( [ if (.data.link.campaignName // "") != "" then {name: "Campaign", value: .data.link.campaignName} else empty end,
                  if (.data.actor.email // "") != "" then {name: "By", value: .data.actor.email} else empty end ] ) }
  elif .type == "link.updated" then
    { icon: "✏️",
      title: "Link \(.data.link.shortUrl) updated",
      url: .data.link.shortUrl,
      fields: ( [ if .data.previous != null and .data.previous.target != .data.link.target
                  then {name: "Target", value: "\(.data.previous.target) → \(.data.link.target)"}
                  else {name: "Target", value: .data.link.target} end,
                  if (.data.actor.email // "") != "" then {name: "By", value: .data.actor.email} else empty end ] ) }
  elif .type == "link.deleted" then
    { icon: "🗑️",
      title: "Link \(.data.link.shortUrl) deleted",
      fields: ( [ {name: "Target", value: .data.link.target},
                  if (.data.actor.email // "") != "" then {name: "By", value: .data.actor.email} else empty end ] ) }
  elif .type == "link.limit_reached" then
    { icon: "⚠️",
      title: "Link \(.data.link.shortUrl) reached its \(.data.period | lnk_period) click limit",
      url: .data.link.shortUrl,
      fields: ( [ {name: "Target", value: .data.link.target},
                  if (.data.bucket // "") != "" then {name: "Period", value: .data.bucket} else empty end ] ) }
  elif .type == "link.down" then
    { icon: "🛑",
      title: "Link \(.data.link.shortUrl) is down: \({"unreachable": "site unreachable", "failing": "site failing", "gone": "page no longer exists"}[.data.cause] // .data.cause)",
      url: .data.link.shortUrl,
      fields: ( [ {name: "Target", value: .data.link.target},
                  if (.data.httpStatus // 0) > 0 then {name: "HTTP status", value: (.data.httpStatus | tostring)} else empty end,
                  if (.data.backup // "") != "" then {name: "Visitors go to", value: .data.backup}
                  elif .data.unavailable == true then {name: "Visitors see", value: "a \"temporarily unavailable\" page"} else empty end ] ) }
  elif .type == "link.recovered" then
    { icon: "✅",
      title: "Link \(.data.link.shortUrl) works again",
      url: .data.link.shortUrl,
      fields: [ {name: "Target", value: .data.link.target} ] }
  elif .type == "link.clicked" then
    { icon: "👆",
      title: (if .data.count == 1 then "1 new click" else "\(.data.count) new clicks" end),
      fields: ( [ .data.clicks[:10][] | {name: (.time | tostring | .[11:19]), value: lnk_click} ]
                + if (.data.clicks | length) > 10 then [{name: "…", value: "and \((.data.clicks | length) - 10) more"}] else [] end ) }
  elif .type == "system.alert" then
    { icon: ({"problem": "🛑", "warning": "⚠️"}[.data.severity] // "ℹ️"),
      title: .data.title,
      text: .data.body,
      url: .data.url,
      fields: [ {name: "Severity", value: .data.severity} ] }
  elif (.type | startswith("request.")) then
    { icon: ({"request.created": "📨", "request.commented": "💬"}[.type] // ({"approved": "✅", "rejected": "⛔"}[.data.request.status] // "↩️")),
      title: ( if .type == "request.created" then "New request: \(.data.request.title)"
               elif .type == "request.commented" then "New comment on: \(.data.request.title)"
               else "Request \(.data.request.status): \(.data.request.title)" end ),
      text: (.data.comment // ""),
      url: .data.request.url,
      fields: ( [ {name: "Type", value: .data.request.type},
                  if (.data.actor.email // "") != "" then {name: "By", value: .data.actor.email} else empty end ] ) }
  elif .type == "org.activity" then
    { icon: (if .data.result == "failure" then "⛔" elif (.data.action | startswith("member.")) then "👤"
             elif (.data.action | startswith("api_token.")) then "🔑" else "🏢" end),
      title: ((.data.action | lnk_action) + (if (.data.object.label // "") != "" then ": \(.data.object.label)" else "" end)
              + (if .data.result == "failure" then " (failed)" else "" end)),
      fields: ( [ (.data.changes // {} | to_entries[]
                   | {name: .key, value: (if (.value.note // "") != "" then .value.note
                                          else "\(.value.before | lnk_text) → \(.value.after | lnk_text)" end)}),
                  if (.data.actor.email // .data.actor.name // "") != "" then {name: "By", value: (.data.actor.email // .data.actor.name)} else empty end ] ) }
  elif .type == "notification.test" then
    { icon: "✅",
      title: "Test notification from lnk.by",
      text: .data.message,
      fields: [ {name: "Subscription", value: .data.subscription} ] }
  else
    { icon: "🔔", title: .type, fields: [] }
  end
  | .fields |= map(.name |= (lnk_text | lnk_trunc(200)) | .value |= (lnk_text | lnk_trunc(1000)));

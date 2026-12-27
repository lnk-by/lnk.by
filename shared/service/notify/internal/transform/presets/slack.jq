# Slack incoming webhook: text (notifications, fallback) + Block Kit blocks.
lnk_message as $m
| { text: ("\($m.icon) \($m.title)" | lnk_slack),
    blocks: (
      [ { type: "section", text: { type: "mrkdwn", text: ("\($m.icon) *\($m.title | lnk_slack | lnk_trunc(2900))*") } } ]
      + if ($m.text // "") != "" then [ { type: "section", text: { type: "mrkdwn", text: ($m.text | lnk_slack | lnk_trunc(2900)) } } ] else [] end
      + if ($m.fields | length) > 0
        then [ { type: "section", fields: [ $m.fields[:10][] | { type: "mrkdwn", text: ("*\(.name | lnk_slack)*\n\(.value | lnk_slack)" | lnk_trunc(1990)) } ] } ]
        else [] end
      + if ($m.url // "") != "" then [ { type: "context", elements: [ { type: "mrkdwn", text: "<\($m.url | lnk_slack | gsub("[|]"; "%7C"))|\($m.url | lnk_slack)>" } ] } ] else [] end
    ) }

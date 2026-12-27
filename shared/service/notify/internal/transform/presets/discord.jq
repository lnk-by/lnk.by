# Discord webhook: one embed; mentions are never parsed (form answers can't ping @everyone).
lnk_message as $m
| { username: "lnk.by",
    allowed_mentions: { parse: [] },
    embeds: [
      { title: ("\($m.icon) \($m.title)" | lnk_trunc(256)),
        description: (($m.text // "") | lnk_trunc(4000)),
        url: (if ($m.url // "") | test("^https?://") then $m.url else null end),
        color: 5793266,
        timestamp: .time,
        fields: [ $m.fields[:25][] | { name: (.name | lnk_trunc(256)), value: ((if .value == "" then "—" else .value end) | lnk_trunc(1024)), inline: false } ] }
      | with_entries(select(.value != null and .value != ""))
    ] }

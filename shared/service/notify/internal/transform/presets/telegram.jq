# Telegram Bot API sendMessage: HTML parse mode, every value escaped; cut at whole lines to stay under
# Telegram's 4096-character limit. chat_id comes from the subscription ($target.chatId).
def budget(n): reduce .[] as $l ({out: [], len: 0, cut: false};
  if .cut then .
  elif .len + ($l | length) + 1 > n then .cut = true | .out += ["…"]
  else .out += [$l] | .len += ($l | length) + 1 end) | .out;
lnk_message as $m
| { chat_id: $target.chatId,
    parse_mode: "HTML",
    disable_web_page_preview: true,
    text: (
      [ "\($m.icon) <b>\($m.title | lnk_trunc(300) | @html)</b>" ]
      + if ($m.text // "") != "" then [ $m.text | lnk_trunc(1000) | @html ] else [] end
      + [ $m.fields[] | "<b>\(.name | @html)</b>: \(.value | @html)" ]
      + if ($m.url // "") | test("^https?://") then [ "<a href=\"\($m.url | @html)\">\($m.url | @html)</a>" ] else [] end
      | budget(3800) | join("\n")
    ) }

# Microsoft Teams "Workflows" webhook (Post to a channel when a webhook request is received):
# a message with one Adaptive Card attachment.
lnk_message as $m
| { type: "message",
    attachments: [
      { contentType: "application/vnd.microsoft.card.adaptive",
        contentUrl: null,
        content: {
          "$schema": "http://adaptivecards.io/schemas/adaptive-card.json",
          type: "AdaptiveCard",
          version: "1.4",
          body: (
            [ { type: "TextBlock", size: "Medium", weight: "Bolder", wrap: true, text: "\($m.icon) \($m.title)" } ]
            + if ($m.text // "") != "" then [ { type: "TextBlock", wrap: true, text: $m.text } ] else [] end
            + if ($m.fields | length) > 0 then [ { type: "FactSet", facts: [ $m.fields[] | { title: .name, value: .value } ] } ] else [] end
          ),
          actions: (if ($m.url // "") | test("^https?://") then [ { type: "Action.OpenUrl", title: "Open", url: $m.url } ] else [] end)
        } } ] }

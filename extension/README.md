# lnk.by browser extension (Chrome, Manifest V3)

Shortens links with the user's own lnk.by account, on any lnk.by server: the server's address is a setting.

## What it does

- **Popup** (toolbar icon, `Alt+Shift+L`): shortens the current page, or any address typed in, in the selected
  organization. The short link is copied, and share buttons open Facebook, X, LinkedIn, WhatsApp, Telegram or
  e-mail.
- **Pick a link** (popup button, `Alt+Shift+K`): links on the page get an outline on hover, and a click shortens the
  link instead of following it. `Esc` leaves.
- **Right-click menu**: *Shorten this link*, *Shorten this page*, and, in a text box, *Insert <last short link>*.
- A result card on the page shows the short link, copies it and offers the share buttons.

### Social networks

The extension never posts by itself. It does two things that help:

1. Share buttons open the network's own share window (`facebook.com/sharer`, `x.com/intent/post`, …). The user
   confirms there.
2. *Insert …* types the short link into the text box the user is writing in, for example a Facebook post. The
   page sees ordinary typing, and the user presses Post.

Posting automatically on facebook.com or instagram.com would break Meta's terms, and those sites change too often
for it to be reliable. Posting to a Page or an Instagram business account with Meta's API needs a Meta app review.
That is server work (backlog).

## Sign-in

1. The user sets the lnk.by address in Options (or in the popup on first use). Chrome asks for access to that
   site only.
2. *Connect* opens `<address>/extension/connect#n=<one-time code>`. If the user isn't signed in, the web app sends
   them to sign in first.
3. Signed in, the page calls `POST /auth/extension-token`. The server issues a 30-day token for this user. The
   page puts it in a `<script type="application/json" id="lnkby-extension-handoff" data-nonce="<code>">` element.
4. The extension reads that element from the tab it opened, checks the code, stores the token
   (`chrome.storage.local`) and closes the tab.

The token never appears in a URL. A page the extension didn't open doesn't have the code. When the token expires,
the API answers 401 and the extension asks the user to connect again. *Disconnect* deletes the token.
The token is tagged as the extension's, and the server won't mint a new extension token from it: a leaked token
can't renew itself, and reconnecting needs a sign-in to the web app.

The API can be on a different address than the web app. In that case the popup asks for access to the API's
address as well.

## Files

| File | Role |
|---|---|
| `manifest.json` | MV3 manifest: permissions, commands, optional host access |
| `background.js` | service worker: menus, shortcuts, sign-in, running the page scripts |
| `lib.js` | settings, API calls, share links, localization, used by every page |
| `popup.*`, `options.*`, `ui.css` | the popup and the options page |
| `content/picker.js`, `content/toast.js` | page scripts, injected only when the user acts |
| `_locales/{en,ru,he}/messages.json` | messages. `textDir` gives each language's direction (Hebrew: `rtl`) |
| `check-messages.mjs` | checks that every used key exists, and that all languages have the same keys and placeholders |

## Build and try

```sh
make extension                # checks the messages, writes bin/lnkby-extension.zip
```

To try it: open `chrome://extensions`, turn on Developer mode, choose *Load unpacked*, and select this folder. Set
the address to the web app, e.g. `http://localhost:5173` with `make run_split`, or `http://localhost:8080` with
`make run_unified`. Then press Connect.

The sign-in route `POST /auth/extension-token` is available when `AUTH_MODE` is `local` or `dev`. With Cognito, the
extension can't connect yet: Cognito sign-in would need its own handoff flow (backlog).

## Adding a language

Copy `_locales/en/messages.json` to `_locales/<code>/messages.json` and translate the `message` values. Keep
`$1`, `$2`, and set `textDir`. Then run `node extension/check-messages.mjs`.

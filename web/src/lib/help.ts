// The "?" help panel's content (docs/HELP_ASSISTANT.md): one short, task-oriented topic per main screen —
// what the screen is for, a few how-tos, and links to related screens. Written in English and translated
// through t(), so the panel follows the UI language. Built in functions (never at module scope).
import { t } from "./i18n";
import type { TourId } from "./tours";

export interface HelpLink {
  to: string;
  label: string;
}

export interface HelpTopic {
  id: string;
  title: string;
  purpose: string;
  howtos: string[];
  related: HelpLink[];
  tour?: TourId; // a guided tour the panel can restart
}

// Related-screen links, by path.
const link = (to: string): HelpLink => {
  const labels: Record<string, string> = {
    "/": t("Links"),
    "/analytics": t("Analytics"),
    "/analytics/flows": t("Flows"),
    "/pages": t("Pages"),
    "/campaigns": t("Campaigns"),
    "/organizations": t("Organization"),
    "/plan": t("Plan"),
    "/referrals": t("Referral bonus"),
    "/api-tokens": t("API tokens"),
    "/settings/notifications": t("Notifications"),
    "/audit": t("Audit log"),
    "/protections": t("Brand protection"),
    "/settings": t("Settings"),
  };
  return { to, label: labels[to] ?? to };
};

function topics(): HelpTopic[] {
  return [
    {
      id: "links",
      title: t("Links"),
      purpose: t("Create short links, QR codes and smart links, and manage the ones you have."),
      howtos: [
        t("Paste a long URL in the form at the top and press Shorten; a custom code needs a plan that allows it."),
        t("Open a link's QR panel to download a QR code; each QR code can have its own ref to count scans apart."),
        t("Turn a link into a smart link to send visitors to different destinations by country, device or time."),
        t("Set a schedule, a click limit or a password on a link in its edit form."),
      ],
      related: [link("/analytics"), link("/campaigns"), link("/pages")],
      tour: "links",
    },
    {
      id: "analytics",
      title: t("Analytics"),
      purpose: t("See how your links perform: clicks over time, countries, devices, referrers and QR scans."),
      howtos: [
        t("Pick a period at the top; the charts and the table follow it."),
        t("Click a link in the table to open its own page with all the details."),
        t("Compare links or periods, and export the numbers as CSV."),
        t("How much you see (daily, hourly, geography) depends on your plan."),
      ],
      related: [link("/"), link("/analytics/flows"), link("/plan")],
      tour: "analytics",
    },
    {
      id: "analytics-detail",
      title: t("Link analytics"),
      purpose: t("Everything about one short link: clicks, visitors, countries, referrers and QR codes."),
      howtos: [
        t("Use the filters to narrow the charts to a country, a device or a referrer."),
        t("Switch between humans and all clicks to see or hide bots."),
        t("Export this link's clicks as CSV from the export menu."),
      ],
      related: [link("/analytics"), link("/")],
    },
    {
      id: "flows",
      title: t("Flows"),
      purpose: t("Follow visitors through smart links, routers and landing pages: where they go and where they drop off."),
      howtos: [
        t("Pick a router or a page to see how its traffic splits between destinations."),
        t("A router without a default destination sends unmatched visitors nowhere; add one in its editor."),
        t("Edit a router from the smart link on the Links screen or from a link-hub page."),
      ],
      related: [link("/"), link("/pages"), link("/analytics")],
      tour: "router",
    },
    {
      id: "pages",
      title: t("Pages"),
      purpose: t("Build landing pages, link hubs, visit cards and PDF brochures without code."),
      howtos: [
        t("Press New page and pick a type; the editor shows a live preview."),
        t("Give a page a short link to share it; its clicks appear in Analytics."),
        t("A link-hub page uses a router: each button is a destination."),
      ],
      related: [link("/"), link("/analytics/flows"), link("/plan")],
    },
    {
      id: "campaigns",
      title: t("Campaigns"),
      purpose: t("Group links of one marketing effort so you can see and manage them together."),
      howtos: [
        t("Create a campaign, then pick it when you create a link."),
        t("Open a campaign to see its links and their combined clicks."),
        t("Your plan sets how many campaigns and links per campaign you may have."),
      ],
      related: [link("/"), link("/analytics")],
    },
    {
      id: "organizations",
      title: t("Organization"),
      purpose: t("Your organization: its members, invitations, roles and settings."),
      howtos: [
        t("Invite a colleague by email; they join with the role you choose."),
        t("Admins manage members, the plan and the organization's settings; members create and see links."),
        t("Switch between your organizations with the selector at the top."),
      ],
      related: [link("/plan"), link("/audit"), link("/settings")],
    },
    {
      id: "plan",
      title: t("Plan"),
      purpose: t("Your plan, what it includes, how much of it you use, and how to change it."),
      howtos: [
        t("The usage card shows each limit; near a limit you can upgrade or earn more with the Referral bonus."),
        t("Pick another plan, or compose your own from the features you need."),
        t("Your subscription's renewal date and payments are shown here."),
      ],
      related: [link("/referrals"), link("/organizations")],
    },
    {
      id: "plan-compose",
      title: t("Compose a plan"),
      purpose: t("Build a plan from the features and amounts you need and see its price."),
      howtos: [
        t("Choose an amount for each feature; the price updates as you go."),
        t("Save to subscribe, or go back to the plan list."),
      ],
      related: [link("/plan")],
    },
    {
      id: "referrals",
      title: t("Referral bonus"),
      purpose: t("Invite friends to lnk.by and earn extra features for your organization while they pay."),
      howtos: [
        t("Share your referral link or invite friends by email."),
        t("Each paying friend adds a bonus; some features are added for every few friends."),
        t("Your bonus is listed here and in the usage meters, marked with 🎁."),
      ],
      related: [link("/plan")],
    },
    {
      id: "api-tokens",
      title: t("API tokens"),
      purpose: t("Tokens let your programs create and read links through the lnk.by API."),
      howtos: [
        t("Create a token, copy it at once — it is shown only once — and keep it secret."),
        t("Revoke a token you no longer use; its programs stop working immediately."),
        t("See the API reference at /docs on the server."),
      ],
      related: [link("/audit"), link("/plan")],
    },
    {
      id: "notifications",
      title: t("Notifications"),
      purpose: t("Send events (new links, clicks, limits) to a webhook, Slack, Microsoft Teams, Telegram or Discord."),
      howtos: [
        t("Add a subscription, pick the channel and paste its webhook URL."),
        t("Use a filter to receive only the events you care about."),
        t("Send a test message to check the channel."),
      ],
      related: [link("/organizations"), link("/audit")],
    },
    {
      id: "audit",
      title: t("Audit log"),
      purpose: t("Who changed what in your organization, and when."),
      howtos: [
        t("Filter by person, action or date."),
        t("Switch to API usage to see what your API tokens did."),
        t("How far back you can see depends on your plan."),
      ],
      related: [link("/organizations"), link("/api-tokens")],
    },
    {
      id: "protections",
      title: t("Brand protection"),
      purpose: t("Stop others from creating short links that impersonate your brand."),
      howtos: [
        t("Request protection for a brand name or a short code; a superadmin reviews it."),
        t("Protected names can't be used in other organizations' short codes."),
      ],
      related: [link("/plan"), link("/organizations")],
    },
    {
      id: "settings",
      title: t("Settings"),
      purpose: t("Your own account: profile, sign-in, language and help tips."),
      howtos: [
        t("Change your name, password or connected accounts."),
        t("Turn help tips on or off with Show help tips."),
      ],
      related: [link("/organizations"), link("/settings/notifications")],
    },
    {
      id: "admin",
      title: t("Administration"),
      purpose: t("Platform administration for superadmins: plans, payments, moderation and system settings."),
      howtos: [
        t("Each administration screen changes the whole platform; be careful."),
        t("System settings shows the AI assistant's usage this month."),
      ],
      related: [link("/organizations")],
    },
  ];
}

// Routes in matching order: the first whose pattern matches the path wins.
const ROUTES: [RegExp, string][] = [
  [/^\/$/, "links"],
  [/^\/analytics\/flows(\/|$)/, "flows"],
  [/^\/analytics\/[^/]+$/, "analytics-detail"],
  [/^\/analytics\/?$/, "analytics"],
  [/^\/pages(\/|$)/, "pages"],
  [/^\/campaigns(\/|$)/, "campaigns"],
  [/^\/organizations(\/|$)/, "organizations"],
  [/^\/plan\/compose(\/|$)/, "plan-compose"],
  [/^\/plan\/?$/, "plan"],
  [/^\/referrals(\/|$)/, "referrals"],
  [/^\/api-tokens(\/|$)/, "api-tokens"],
  [/^\/settings\/notifications(\/|$)/, "notifications"],
  [/^\/settings\/?$/, "settings"],
  [/^\/audit(\/|$)/, "audit"],
  [/^\/protections(\/|$)/, "protections"],
  [/^\/admin(\/|$)/, "admin"],
];

/** The topic id for an in-app path, or null when the screen has no help (sign-in pages and the like). */
export function topicIdFor(path: string): string | null {
  const p = path.split(/[?#]/)[0] || "/";
  for (const [re, id] of ROUTES) if (re.test(p)) return id;
  return null;
}

/** The help topic for an in-app path, or null. */
export function helpFor(path: string): HelpTopic | null {
  const id = topicIdFor(path);
  return id ? (topics().find((x) => x.id === id) ?? null) : null;
}

/** Every topic (tests). */
export const allTopics = () => topics();

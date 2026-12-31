import { Navigate, Route, Routes, useLocation } from "react-router-dom";
import AppShell from "./components/AppShell";
import Login from "./routes/Login";
import Signup from "./routes/Signup";
import ForgotPassword from "./routes/ForgotPassword";
import ResetPassword from "./routes/ResetPassword";
import VerifyEmail from "./routes/VerifyEmail";
import AuthCallback from "./routes/AuthCallback";
import Links from "./routes/Links";
import Analytics from "./routes/Analytics";
import AnalyticsDetail from "./routes/AnalyticsDetail";
import Flows from "./routes/Flows";
import Pages from "./routes/Pages";
import PageEditor from "./routes/PageEditor";
import Plan from "./routes/Plan";
import PlanAdmin from "./routes/PlanAdmin";
import PlanComposer from "./routes/PlanComposer";
import AdminUsers from "./routes/AdminUsers";
import Campaigns from "./routes/Campaigns";
import CampaignDetail from "./routes/CampaignDetail";
import Organizations from "./routes/Organizations";
import AcceptInvite from "./routes/AcceptInvite";
import BrandProtection from "./routes/BrandProtection";
import Monitoring from "./routes/Monitoring";
import AdminSafety from "./routes/AdminSafety";
import AdminSettings from "./routes/AdminSettings";
import AdminAudit from "./routes/AdminAudit";
import AdminPayments from "./routes/AdminPayments";
import OrgAudit from "./routes/OrgAudit";
import Settings from "./routes/Settings";
import SuperadminAccept from "./routes/SuperadminAccept";
import ExtensionConnect from "./routes/ExtensionConnect";
import FakeCheckout from "./routes/FakeCheckout";
import PaddleCheckout from "./routes/PaddleCheckout";
import ApiTokens from "./routes/ApiTokens";
import Notifications from "./routes/Notifications";
import ConversionSettings from "./routes/ConversionSettings";
import Inbox from "./routes/Inbox";
import Requests, { NewRequest, RequestDetail } from "./routes/Requests";
import Referrals from "./routes/Referrals";
import ContestRules from "./routes/ContestRules";
import Join from "./routes/Join";
import AdminReferrals from "./routes/AdminReferrals";
import { BlockedOverlay } from "./components/BlockedOverlay";
import { LanguageSelect } from "./components/LanguageSelect";

// Pages outside the app shell that still need a language switch (sign-in and invitation pages).
const STANDALONE = /^\/(login|signup|forgot|reset|verify|join|auth\/|invite\/|superadmin-invite\/)/;

// RenamedTo redirects an old path to its new name, keeping the query (e.g. /admin/billing?org=… →
// /admin/payments?org=…).
function RenamedTo({ path }: { path: string }) {
  const { search, hash } = useLocation();
  return <Navigate to={path + search + hash} replace />;
}

export default function App() {
  const { pathname } = useLocation();
  return (
    <>
      <BlockedOverlay />
      {STANDALONE.test(pathname) && <div className="auth-lang"><LanguageSelect /></div>}
      <Routes>
      <Route path="/login" element={<Login />} />
      <Route path="/signup" element={<Signup />} />
      <Route path="/forgot" element={<ForgotPassword />} />
      <Route path="/reset" element={<ResetPassword />} />
      <Route path="/verify" element={<VerifyEmail />} />
      <Route path="/auth/callback" element={<AuthCallback />} />
      {/* full-screen pages outside the app shell */}
      <Route path="/pages/:id" element={<PageEditor />} />
      <Route path="/invite/:token" element={<AcceptInvite />} />
      <Route path="/join" element={<Join />} />
      <Route path="/superadmin-invite/:token" element={<SuperadminAccept />} />
      <Route path="/extension/connect" element={<ExtensionConnect />} />
      <Route path="/billing/fake/checkout/:id" element={<FakeCheckout />} />
      <Route path="/billing/paddle/checkout" element={<PaddleCheckout />} />
      <Route element={<AppShell />}>
        <Route index element={<Links />} />
        <Route path="/analytics" element={<Analytics />} />
        <Route path="/api-tokens" element={<ApiTokens />} />
        <Route path="/analytics/flows" element={<Flows />} />
        <Route path="/analytics/flows/:kind/:id" element={<Flows />} />
        <Route path="/analytics/:key" element={<AnalyticsDetail />} />
        <Route path="/pages" element={<Pages />} />
        <Route path="/campaigns" element={<Campaigns />} />
        <Route path="/campaigns/:id" element={<CampaignDetail />} />
        <Route path="/organizations" element={<Organizations />} />
        <Route path="/settings" element={<Settings />} />
        <Route path="/settings/notifications" element={<Notifications />} />
        <Route path="/settings/conversions" element={<ConversionSettings />} />
        <Route path="/inbox" element={<Inbox />} />
        <Route path="/requests" element={<Requests />} />
        <Route path="/requests/new" element={<NewRequest />} />
        <Route path="/requests/:id" element={<RequestDetail />} />
        <Route path="/protections" element={<BrandProtection />} />
        <Route path="/monitoring" element={<Monitoring />} />
        <Route path="/plan" element={<Plan />} />
        <Route path="/referrals" element={<Referrals />} />
        <Route path="/referrals/contest-rules" element={<ContestRules />} />
        <Route path="/plan/compose" element={<PlanComposer />} />
        <Route path="/admin/plans" element={<PlanAdmin />} />
        <Route path="/admin/users" element={<AdminUsers />} />
        <Route path="/admin/safety" element={<AdminSafety />} />
        <Route path="/admin/settings" element={<AdminSettings />} />
        <Route path="/admin/audit" element={<AdminAudit />} />
        <Route path="/admin/payments" element={<AdminPayments />} />
        <Route path="/admin/billing" element={<RenamedTo path="/admin/payments" />} />
        <Route path="/admin/referrals" element={<AdminReferrals />} />
        <Route path="/audit" element={<OrgAudit />} />
      </Route>
      <Route path="*" element={<Navigate to="/" replace />} />
      </Routes>
    </>
  );
}

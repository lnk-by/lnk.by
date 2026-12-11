import { Navigate, Route, Routes } from "react-router-dom";
import AppShell from "./components/AppShell";
import Login from "./routes/Login";
import Links from "./routes/Links";
import Analytics from "./routes/Analytics";
import AnalyticsDetail from "./routes/AnalyticsDetail";
import Pages from "./routes/Pages";
import PageEditor from "./routes/PageEditor";
import Plan from "./routes/Plan";
import PlanAdmin from "./routes/PlanAdmin";
import Campaigns from "./routes/Campaigns";
import CampaignDetail from "./routes/CampaignDetail";

export default function App() {
  return (
    <Routes>
      <Route path="/login" element={<Login />} />
      {/* the editor is full-screen (its own canvas), outside the app shell */}
      <Route path="/pages/:id" element={<PageEditor />} />
      <Route element={<AppShell />}>
        <Route index element={<Links />} />
        <Route path="/analytics" element={<Analytics />} />
        <Route path="/analytics/:key" element={<AnalyticsDetail />} />
        <Route path="/pages" element={<Pages />} />
        <Route path="/campaigns" element={<Campaigns />} />
        <Route path="/campaigns/:id" element={<CampaignDetail />} />
        <Route path="/plan" element={<Plan />} />
        <Route path="/admin/plans" element={<PlanAdmin />} />
      </Route>
      <Route path="*" element={<Navigate to="/" replace />} />
    </Routes>
  );
}

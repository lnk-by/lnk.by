import { Navigate, Route, Routes } from "react-router-dom";
import AppShell from "./components/AppShell";
import Login from "./routes/Login";
import Links from "./routes/Links";
import Analytics from "./routes/Analytics";
import Pages from "./routes/Pages";

export default function App() {
  return (
    <Routes>
      <Route path="/login" element={<Login />} />
      <Route element={<AppShell />}>
        <Route index element={<Links />} />
        <Route path="/analytics" element={<Analytics />} />
        <Route path="/pages" element={<Pages />} />
      </Route>
      <Route path="*" element={<Navigate to="/" replace />} />
    </Routes>
  );
}

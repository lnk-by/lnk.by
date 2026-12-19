import React, { useSyncExternalStore } from "react";
import ReactDOM from "react-dom/client";
import { BrowserRouter } from "react-router-dom";
import App from "./App";
import { ConfirmProvider } from "./components/Confirm";
import { initTheme } from "./lib/theme";
import { initI18n, language, subscribe } from "./lib/i18n";
import "./index.css";

initTheme();

// Re-mount the whole app when the UI language changes, so every t() re-runs (the URL is kept).
function Root() {
  const lang = useSyncExternalStore(subscribe, language);
  return (
    <ConfirmProvider key={lang}>
      <App />
    </ConfirmProvider>
  );
}

void initI18n().finally(() => {
  ReactDOM.createRoot(document.getElementById("root")!).render(
    <React.StrictMode>
      <BrowserRouter>
        <Root />
      </BrowserRouter>
    </React.StrictMode>,
  );
});

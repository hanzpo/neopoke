import { StrictMode } from "react";
import { createRoot } from "react-dom/client";
import App from "./App.tsx";
import { watchForNewBuild } from "./fresh.ts";
import "@fontsource-variable/inter";
import "./styles.css";
import { applyTheme } from "./prefs.ts";

applyTheme();

createRoot(document.getElementById("root")!).render(
  <StrictMode>
    <App />
  </StrictMode>,
);

watchForNewBuild();

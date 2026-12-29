// @vitest-environment jsdom
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeAll, expect, it, vi } from "vitest";
import { initI18n, language, setLanguage } from "../lib/i18n";
import { LanguageSelect } from "./LanguageSelect";
import { langName, PageLangOptions } from "./PageLangOptions";

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

let host: HTMLDivElement | null = null;
let root: Root | null = null;
beforeAll(async () => {
  localStorage.clear();
  vi.spyOn(navigator, "languages", "get").mockReturnValue(["ru-RU", "en-US"]);
  await initI18n();
  await setLanguage("en");
});
afterEach(async () => { act(() => root?.unmount()); host?.remove(); host = null; root = null; await setLanguage("en"); });

function mount(node: JSX.Element) {
  host = document.createElement("div");
  document.body.appendChild(host);
  root = createRoot(host);
  act(() => root!.render(node));
}
const groups = () => [...host!.querySelectorAll("optgroup")].map((g) => ({ label: g.label, values: [...g.querySelectorAll("option")].map((o) => o.value) }));

it("lists the system languages first, then all by native name, and switches", async () => {
  mount(<LanguageSelect className="x" />);
  const sel = host!.querySelector("select")!;
  expect(groups()).toEqual([
    { label: "Your languages", values: ["ru", "en"] },
    { label: "All languages", values: ["en", "ru", "he"] },
  ]);
  expect([...sel.options].find((o) => o.value === "he")!.textContent).toBe("עברית · Hebrew");
  expect(sel.value).toBe("en");
  await act(async () => { sel.value = "ru"; sel.dispatchEvent(new Event("change", { bubbles: true })); });
  expect(language()).toBe("ru");
  expect(host!.querySelector("select")!.value).toBe("ru");
});

it("offers page languages: mine first, sorted, without excluded, keeping an unknown current one", () => {
  mount(<select><PageLangOptions exclude={["en"]} current="tlh" /></select>);
  const [mine, all] = groups();
  expect(mine).toEqual({ label: "Your languages", values: ["ru"] });
  expect(all.values).not.toContain("en");
  expect(all.values).toContain("tlh");
  const names = all.values.map(langName);
  expect(names).toEqual([...names].sort((a, b) => a.localeCompare(b)));
  expect(langName("de")).toBe("German");
});

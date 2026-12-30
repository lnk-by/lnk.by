// @vitest-environment jsdom
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, expect, it, vi } from "vitest";
import { COUNTRY_CODES } from "../lib/countries";
import { CountrySelect } from "./CountrySelect";

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

let host: HTMLDivElement | null = null;
let root: Root | null = null;
afterEach(() => { act(() => root?.unmount()); host?.remove(); host = null; root = null; });

function render(props: Partial<Parameters<typeof CountrySelect>[0]> = {}) {
  const onChange = vi.fn();
  host = document.createElement("div");
  document.body.appendChild(host);
  root = createRoot(host);
  act(() => root!.render(<CountrySelect value="DE" onChange={onChange} {...props} />));
  return { sel: host.querySelector("select")!, onChange };
}

it("lists every country with an empty option and reports a pick", () => {
  const { sel, onChange } = render();
  expect(sel.options).toHaveLength(COUNTRY_CODES.length + 1);
  expect(sel.options[0].value).toBe("");
  expect(sel.options[0].textContent).toBe("— None —");
  expect(sel.selectedOptions[0].textContent).toBe("🇩🇪 Germany (DE)");
  act(() => { sel.value = "FR"; sel.dispatchEvent(new Event("change", { bubbles: true })); });
  expect(onChange).toHaveBeenCalledWith("FR");
});

it("can drop or relabel the empty option and be disabled", () => {
  expect(render({ allowEmpty: false }).sel.options).toHaveLength(COUNTRY_CODES.length);
  act(() => root!.unmount()); host!.remove();
  const { sel } = render({ emptyLabel: "Any", disabled: true, value: "" });
  expect(sel.options[0].textContent).toBe("Any");
  expect(sel.disabled).toBe(true);
});

import { useEffect, useState } from "react";
import { useSearchParams } from "react-router-dom";
import { api } from "../api/client";
import { useSession } from "../lib/useSession";
import { SCOPE_ALL, orgLabel, wantsAllOrgs } from "../lib/orgScope";
import { t } from "../lib/i18n";

// The superadmin "All organizations" view of a resource list page (docs/AUTHZ.md, "Superadmin list scope").
export interface OrgScopeState {
  superadmin: boolean;
  // every organization's items (?scope=all in the page URL); only ever true for a superadmin
  all: boolean;
  // false while ?scope=all waits for the superadmin check, so the page doesn't load the wrong scope first
  ready: boolean;
  setAll: (all: boolean) => void;
  // org id → name, loaded (one GET /admin/organizations) only in the all-organizations view
  names: ReadonlyMap<string, string>;
}

export function useOrgScope(): OrgScopeState {
  const { isLoggedIn } = useSession();
  const [params, setParams] = useSearchParams();
  const requested = wantsAllOrgs(params);
  const [superadmin, setSuperadmin] = useState<boolean | null>(null);
  const [names, setNames] = useState<ReadonlyMap<string, string>>(new Map());

  useEffect(() => {
    if (!isLoggedIn) {
      setSuperadmin(false);
      return;
    }
    let alive = true;
    api.me().then((me) => alive && setSuperadmin(!!me.superadmin), () => alive && setSuperadmin(false));
    return () => {
      alive = false;
    };
  }, [isLoggedIn]);

  const all = requested && superadmin === true;
  useEffect(() => {
    if (!all || names.size > 0) return;
    let alive = true;
    api.listAdminOrgs().then((orgs) => alive && setNames(new Map(orgs.map((o) => [o.id, o.name]))), () => {});
    return () => {
      alive = false;
    };
  }, [all, names.size]);

  const setAll = (on: boolean) =>
    setParams((p) => {
      const next = new URLSearchParams(p);
      if (on) next.set("scope", SCOPE_ALL);
      else next.delete("scope");
      return next;
    }, { replace: true });

  return { superadmin: superadmin === true, all, ready: !requested || superadmin !== null, setAll, names };
}

/** The superadmin's "This organization | All organizations" switch (as on Analytics); nothing for anyone else. */
export function OrgScopeSwitch({ scope }: { scope: OrgScopeState }) {
  if (!scope.superadmin) return null;
  return (
    <div className="seg" role="group" aria-label={t("Scope")}>
      <button type="button" aria-pressed={!scope.all} onClick={() => scope.setAll(false)}>{t("This organization")}</button>
      <button type="button" aria-pressed={scope.all} onClick={() => scope.setAll(true)}>{t("All organizations")}</button>
    </div>
  );
}

/** The Organization column's cell: the org's name and a short id (same-named orgs), the full id on hover. */
export function OrgCell({ id, names }: { id: string | null | undefined; names: ReadonlyMap<string, string> }) {
  const l = orgLabel(id, names);
  if (!l) return <span className="muted" title={t("No organization")}>—</span>;
  return (
    <span title={l.title}>
      {l.name || <span className="muted">{t("Unknown organization")}</span>}{" "}
      <code className="muted" dir="ltr" style={{ fontSize: 11 }}>{l.short}</code>
    </span>
  );
}

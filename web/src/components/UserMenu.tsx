import { useEffect, useRef, useState } from "react";
import { useNavigate } from "react-router-dom";
import { avatarColor, initials } from "../lib/avatar";
import type { Me } from "../api/types";
import { t } from "../lib/i18n";
import { BONUS_ICON } from "../lib/bonus";

// The top-right account menu: an initials avatar that opens a dropdown (identity + navigation +
// sign out), the way most "standard" web apps present the signed-in user.
export function UserMenu({ me, referrals = false, onSignOut }: { me: Me; referrals?: boolean; onSignOut: () => void }) {
  const [open, setOpen] = useState(false);
  const navigate = useNavigate();
  const ref = useRef<HTMLDivElement>(null);

  useEffect(() => {
    if (!open) return;
    const onDoc = (e: MouseEvent) => {
      if (ref.current && !ref.current.contains(e.target as Node)) setOpen(false);
    };
    const onEsc = (e: KeyboardEvent) => e.key === "Escape" && setOpen(false);
    document.addEventListener("mousedown", onDoc);
    document.addEventListener("keydown", onEsc);
    return () => {
      document.removeEventListener("mousedown", onDoc);
      document.removeEventListener("keydown", onEsc);
    };
  }, [open]);

  const display = me.name && me.name !== me.email ? me.name : me.email;
  const ini = initials(me.name || me.email);
  const bg = avatarColor(me.email);
  const go = (to: string) => {
    setOpen(false);
    navigate(to);
  };

  return (
    <div className="usermenu" ref={ref}>
      <button className="avatar-btn" onClick={() => setOpen((o) => !o)} aria-haspopup="menu" aria-expanded={open} title={display}>
        <span className="avatar" style={{ background: bg }}>{ini}</span>
      </button>
      {open && (
        <div className="usermenu-pop" role="menu">
          <div className="usermenu-head">
            <span className="avatar lg" style={{ background: bg }}>{ini}</span>
            <div className="usermenu-id">
              <strong title={display}>{display}</strong>
              <span className="muted" title={me.email} dir="ltr">{me.email}</span>
            </div>
          </div>
          <button className="usermenu-item" role="menuitem" onClick={() => go("/settings")}><span className="g">⚙️</span> {t("Settings")}</button>
          <button className="usermenu-item" role="menuitem" onClick={() => go("/organizations")}><span className="g">🏢</span> {t("Organizations")}</button>
          {referrals && (
            <button className="usermenu-item" role="menuitem" onClick={() => go("/referrals")}><span className="g" aria-hidden="true">{BONUS_ICON}</span> {t("Referral bonus")}</button>
          )}
          {me.superadmin && (
            <button className="usermenu-item" role="menuitem" onClick={() => go("/admin/settings")}><span className="g">🛡️</span> {t("System settings")}</button>
          )}
          <div className="usermenu-sep" />
          <button className="usermenu-item" role="menuitem" onClick={() => { setOpen(false); onSignOut(); }}><span className="g">↩</span> {t("Sign out")}</button>
        </div>
      )}
    </div>
  );
}

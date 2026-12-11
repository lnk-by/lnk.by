import { useNavigate } from "react-router-dom";

// One consistent upgrade control used everywhere we surface a locked/premium feature, so
// the "Upgrade" button always looks the same and always lands on the plan screen.
export function UpgradeButton({ label = "Upgrade", small = true }: { label?: string; small?: boolean }) {
  const navigate = useNavigate();
  return (
    <button type="button" className={"btn btn-primary" + (small ? " btn-sm" : "")} onClick={() => navigate("/plan")}>
      {label}
    </button>
  );
}

// Overlay for a blurred/locked block (its content is rendered behind it, blurred by CSS).
export function LockOverlay({ note }: { note: string }) {
  return (
    <div className="locked-overlay">
      <span className="locked-ico">🔒</span>
      <p>{note}</p>
      <UpgradeButton label="Upgrade to unlock" />
    </div>
  );
}

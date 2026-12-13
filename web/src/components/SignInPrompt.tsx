import { useNavigate } from "react-router-dom";

// A friendly signed-out gate: icon, heading, a line of context, and a clear Sign in button —
// shown on pages that need an account, instead of a bare "Sign in to …" sentence.
export function SignInPrompt({ note }: { note: string }) {
  const navigate = useNavigate();
  return (
    <div className="card signin-prompt">
      <div className="signin-ico" aria-hidden="true">🔐</div>
      <h2>Sign in to continue</h2>
      <p className="muted">{note}</p>
      <button className="btn btn-primary" onClick={() => navigate("/login")}>Sign in</button>
    </div>
  );
}

export default function Analytics() {
  return (
    <>
      <div className="page-head">
        <div>
          <h1>Analytics</h1>
          <div className="sub">Per-link stats from GET /shorturls/:id/stats</div>
        </div>
      </div>
      <div className="card">
        <div className="empty">
          Analytics view is next. It will render the stats endpoint — clicks over time,
          countries, devices and referrers — with the premium cuts behind an upgrade.
        </div>
      </div>
    </>
  );
}

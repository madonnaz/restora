const $ = (selector) => document.querySelector(selector);
const examples = {
  pg: `apiVersion: restora.sh/v1alpha1
kind: BackupPolicy
metadata:
  name: legacy-payments
  namespace: backups
spec:
  source:
    existingBackups:
      match: "**/*.sql.gz"
      minAge: 15m
      maxAge: 24h
      checksum:
        algorithm: sha256
        suffix: ".sha256"
        required: true
      format: pg_dump_plain
      compression: gzip
      postgres: {version: "17"}
  storage:
    ref: external-s3
    prefix: legacy/payments/
  verification:
    enabled: true
    runOnCreate: true
    schedule: "0 6 * * *"
    skipAlreadyVerified: true
    checks:
      - name: orders
        tableExists: {table: public.orders}
`,
  stream: `apiVersion: restora.sh/v1alpha1
kind: BackupPolicy
metadata:
  name: shop-percona
  namespace: backups
spec:
  source:
    existingBackups:
      match: "*-full_backup"
      minAge: 15m
      format: xbstream
      percona: {version: "8.0.36"}
  storage:
    ref: external-s3
    prefix: shop/xtrabackup/
  verification:
    enabled: true
    schedule: "0 6 * * *"
    timeout: 2h
    scratch:
      emptyDir:
        sizeLimit: 150Gi
    checks:
      - name: orders
        sql:
          query: SELECT COUNT(*) FROM shop.orders
          expect: {gt: 0}
`,
  cloud: `apiVersion: restora.sh/v1alpha1
kind: BackupPolicy
metadata:
  name: shop-percona
  namespace: backups
spec:
  source:
    existingBackups:
      match: "*.md5"
      minAge: 15m
      format: xbcloud
      percona: {version: "8.0.36"}
  storage:
    ref: external-s3
    prefix: shop/xtrabackup/
  verification:
    enabled: true
    schedule: "0 6 * * *"
    timeout: 2h
    scratch:
      emptyDir:
        sizeLimit: 150Gi
    checks:
      - name: orders
        sql:
          query: SELECT COUNT(*) FROM shop.orders
          expect: {gt: 0}
`,
};

function showPolicy() {
  const format = $("#format").value;
  const code = $("#yaml");
  const hour = $("#hour").value;
  const time = hour.padStart(2, "0") + ":00";
  const pg = format === "pg";
  $("#version").parentElement.hidden = !pg;
  $("#setup").href = pg ? "docs.html#operator" : "docs.html#percona";
  code.textContent = examples[format]
    .replace(
      'postgres: {version: "17"}',
      'postgres: {version: "' + $("#version").value + '"}',
    )
    .replace('schedule: "0 6 ', 'schedule: "0 ' + hour + " ");
  code.parentElement.scrollTop = 0;
  $("#hint").textContent =
    format === "pg"
      ? "This policy requires a .sha256 sidecar and checks for public.orders on creation and daily at " +
        time +
        " UTC."
      : "Experimental. Enable the Percona runner and size scratch storage for the expanded backup. " +
        (format === "stream"
          ? "Use a full compressed XtraBackup stream."
          : "Select the completed inventory from xbcloud put --md5.");
}

if ($("#format")) {
  for (let h = 0; h < 24; h++) {
    $("#hour").add(
      new Option(String(h).padStart(2, "0") + ":00", h, h === 6, h === 6),
    );
  }
  for (const id of ["#format", "#version", "#hour"])
    $(id).onchange = showPolicy;
  showPolicy();
}

for (const button of document.querySelectorAll(".copy")) {
  const code = button.parentElement.nextElementSibling.querySelector("code");
  const label = button.textContent;
  button.onclick = async () => {
    try {
      await navigator.clipboard.writeText(code.textContent);
      button.textContent = "Copied";
    } catch {
      const selection = window.getSelection();
      selection.selectAllChildren(code);
      button.textContent = "Copy selection";
    }
    button.disabled = true;
    setTimeout(() => {
      button.disabled = false;
      button.textContent = label;
    }, 1700);
  };
}

if ($("#run")) {
  const run = $("#run");
  const scenario = $("#scenario");
  const steps = [...document.querySelectorAll("#steps li")];
  const times = [8, 2, 27, 1];
  function render(count) {
    const bad = scenario.value === "bad";
    const old = scenario.value === "old";
    $("#fresh").textContent = old ? "Exceeded · 24h" : "24h";
    $("#fresh").className = old ? "failed" : "";
    const done = count === steps.length;
    const state = $("#status");
    state.textContent = done
      ? old
        ? "× Stale"
        : bad
          ? "× Failed"
          : "✓ Verified"
      : count < 0
        ? "Ready"
        : "Running…";
    state.className = done ? (bad || old ? "failed" : "") : "waiting";
    $("#file").textContent =
      "legacy/payments/" +
      (old ? "previous-day/0500" : bad ? "0800" : "0600") +
      ".sql.gz";
    $("#age").textContent = old ? "27h 16m" : bad ? "16m 30s" : "2h 16m";
    $("#elapsed").textContent =
      count < 0 ? "—" : times.slice(0, count).reduce((a, b) => a + b, 0) + "s";
    steps.forEach((step, index) => {
      const error = bad && done && index === 3;
      step.className = index >= count ? "waiting" : error ? "failed" : "";
      step.dataset.time = index >= count ? "—" : times[index] + "s";
      if (index === 3)
        step.textContent = error
          ? "public.orders missing"
          : "Check public.orders";
    });
  }
  scenario.onchange = () => render(-1);
  run.onclick = async () => {
    run.disabled = scenario.disabled = true;
    render(0);
    for (let i = 1; i <= steps.length; i++) {
      await new Promise((resolve) => setTimeout(resolve, 600));
      render(i);
    }
    run.disabled = scenario.disabled = false;
  };
  render(4);
}

if ($(".manual")) {
  const links = [...document.querySelectorAll(".manual nav a")];
  const markSection = () => {
    const bottom =
      window.scrollY + innerHeight >= document.documentElement.scrollHeight - 2;
    const active = bottom
      ? links.at(-1)
      : links
          .filter((link) => $(link.hash).getBoundingClientRect().top <= 100)
          .pop();
    links.forEach((link) => {
      if (link === active) link.setAttribute("aria-current", "location");
      else link.removeAttribute("aria-current");
    });
  };
  window.addEventListener("scroll", markSection, { passive: true });
  markSection();
}

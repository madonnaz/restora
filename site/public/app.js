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
  mysql: `apiVersion: restora.sh/v1alpha1
kind: BackupPolicy
metadata:
  name: shop-mysql
  namespace: backups
spec:
  source:
    existingBackups:
      match: "*.sql.gz"
      minAge: 15m
      format: mysqldump
      compression: gzip
      percona: {version: "8.0.36"}
  storage:
    ref: external-s3
    prefix: shop/logical/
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
          query: SELECT COUNT(*) FROM restora.orders
          expect: {gt: 0}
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
        (format === "mysql"
          ? "Use Restora v0.2.0 or later with a single database."
          : format === "stream"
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
  // Recorded times include sandbox setup and cleanup in the total.
  // SHA-256 was computed while downloading, without an independent sidecar.
  const cases = {
    recent: {
      total: "642ms",
      actual: "1h ago",
      explanation: "The latest order falls within the 24-hour window.",
    },
    stale: {
      total: "631ms",
      actual: "3 days ago",
      reason: "DataTooOld",
      explanation:
        "The restore succeeded. The newest order is 72 hours old, beyond the 24-hour limit. Check the source and export schedule.",
    },
    future: {
      total: "669ms",
      actual: "3 days ahead",
      reason: "DataInFuture",
      explanation:
        "The newest order is dated after verification started. Check the source clock and time zone.",
    },
    extension: {
      total: "612ms",
      restore: "2ms",
      reason: "MissingExtension",
      explanation:
        "PostgreSQL could not load an extension. Check the extension and PostgreSQL version in the runner image.",
    },
    role: {
      total: "709ms",
      restore: "3ms",
      reason: "MissingRole",
      explanation:
        "A row-level security policy references a missing role. Review the roles required by the dump.",
    },
    bad: {
      simulated: true,
      file: "legacy/payments/0800.sql.gz",
      total: "38s",
      age: "16m 30s",
      reason: "Table missing",
      measure: "public.orders",
      actual: "Missing",
      explanation:
        "PostgreSQL started, but the orders table is missing. Review the dump filters.",
    },
    old: {
      simulated: true,
      file: "legacy/payments/previous-day/0500.sql.gz",
      total: "38s",
      age: "27h 16m",
      reason: "BackupTooOld",
      measure: "Object age limit",
      actual: "24h",
      explanation:
        "The table exists. The S3 upload exceeds the age limit. Check the backup schedule.",
    },
  };

  function render(count = steps.length) {
    const key = scenario.value;
    const sample = cases[key];
    const done = count === steps.length;
    const failed = Boolean(sample.reason);
    const stop = sample.restore ? 2 : key === "bad" ? 3 : -1;
    const times = sample.simulated
      ? ["8s", "2s", "27s", "1s"]
      : ["1ms", "included", sample.restore || "6ms", "3ms"];
    const state = $("#status");
    state.textContent = !done
      ? "Replaying…"
      : key === "old"
        ? "× Stale"
        : failed
          ? "× Failed"
          : "✓ Verified";
    state.className = !done ? "waiting" : failed ? "failed" : "";
    $("#file").textContent = sample.file || "s3://backups/" + key + ".sql.gz";
    $("#demo-source").textContent = sample.simulated
      ? "Simulated example with illustrative timings."
      : "Recorded with a local v0.3.0 build on synthetic data.";
    $("#age").textContent = sample.age || "0s";
    $("#elapsed").textContent = done ? sample.total : "—";
    steps[1].textContent = sample.simulated
      ? "Verify SHA-256"
      : "Compute SHA-256";
    steps[3].textContent = sample.simulated
      ? "Check public.orders"
      : "Check latest order";
    steps.forEach((step, index) => {
      const skipped = stop >= 0 && index > stop;
      step.className =
        index >= count || skipped ? "waiting" : index === stop ? "failed" : "";
      step.dataset.time =
        index >= count ? "—" : skipped ? "skipped" : times[index];
    });
    $("#measure").textContent = sample.measure || "Latest order";
    $("#actual").textContent = done ? sample.actual || "Not checked" : "—";
    $("#actual").className =
      !done || sample.restore ? "waiting" : failed ? "failed" : "";
    $("#reason").textContent = done
      ? sample.reason || "Passed"
      : "Replaying steps";
    $("#reason").className = state.className;
    $("#explanation").textContent = done
      ? sample.explanation
      : steps[count].textContent;
    const report = $("#full-report");
    report.hidden = Boolean(sample.simulated);
    if (sample.simulated) report.removeAttribute("href");
    else report.href = "report-" + key + ".html";
  }

  scenario.onchange = () => render();
  run.onclick = async () => {
    run.disabled = scenario.disabled = true;
    const end = cases[scenario.value].restore ? 3 : steps.length;
    for (let i = 0; i < end; i++) {
      render(i);
      await new Promise((resolve) => setTimeout(resolve, 450));
    }
    render();
    run.disabled = scenario.disabled = false;
  };
  render();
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

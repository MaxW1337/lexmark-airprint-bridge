const $ = (sel) => document.querySelector(sel);
const $$ = (sel) => Array.from(document.querySelectorAll(sel));

let printersCache = [];

function toast(msg, isError = false) {
  const el = $('#toast');
  el.textContent = msg;
  el.classList.toggle('error', isError);
  el.classList.remove('hidden');
  clearTimeout(window._toastTimer);
  window._toastTimer = setTimeout(() => el.classList.add('hidden'), 4500);
}

async function api(path, opts = {}) {
  const res = await fetch(path, {
    headers: { 'Content-Type': 'application/json', ...(opts.headers || {}) },
    ...opts,
  });
  const text = await res.text();
  let data = null;
  try { data = text ? JSON.parse(text) : null; } catch { data = text; }
  if (!res.ok) {
    throw new Error((data && data.error) || `HTTP ${res.status}`);
  }
  return data;
}

function escapeHtml(s) {
  return String(s ?? '').replace(/[&<>"']/g, (c) => ({
    '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;'
  }[c]));
}

async function loadStatus() {
  const s = await api('/api/status');
  $('#status-line').textContent =
    `v${s.build.version} • IPP :${s.ipp_port} • ${s.printers} Drucker • Queue: ${s.queue_depth || 0} (${s.workers || 2} Worker) • ${s.jobs_ok} OK / ${s.jobs_failed} Fehler`;
}

async function loadPrinters() {
  const list = await api('/api/printers');
  printersCache = list || [];
  const grid = $('#printers-grid');
  const sel = $('#tp-printer');

  if (printersCache.length === 0) {
    grid.innerHTML = `<div class="card"><p class="meta">Noch keine Drucker erkannt. Starte einen Scan oder füge deinen Lexmark CX517de manuell hinzu.</p></div>`;
    sel.innerHTML = `<option value="">Kein Drucker verfügbar</option>`;
    return;
  }

  sel.innerHTML = printersCache
    .map((p) => `<option value="${escapeHtml(p.id)}">${escapeHtml(p.name)} (${escapeHtml(p.host)})</option>`)
    .join('');

  grid.innerHTML = printersCache.map((p) => {
    const supplies = (p.snmp && p.snmp.supplies) || [];
    const tonerHtml = supplies.length ? `<div class="toner-list">${supplies.map((sp) => `
      <div class="toner-row">
        <div>${escapeHtml(sp.name)} — ${sp.level >= 0 ? sp.level + '%' : 'unbekannt'}</div>
        <div class="toner-bar"><div class="toner-fill ${escapeHtml(sp.color || '')}" style="width:${Math.max(0, Math.min(100, sp.level))}%"></div></div>
      </div>`).join('')}</div>` : '';

    return `
      <div class="card printer-card">
        <h3>${escapeHtml(p.name)}</h3>
        <div class="meta">${escapeHtml(p.model)} • ${escapeHtml(p.host)}:${p.ipp_port}${p.location ? ' • ' + escapeHtml(p.location) : ''}</div>
        <div class="badges">
          <span class="badge ${p.enabled ? 'ok' : 'warn'}">${p.enabled ? 'Aktiv' : 'Deaktiviert'}</span>
          <span class="badge">Backend: ${escapeHtml(p.backend_mode).toUpperCase()}</span>
          ${p.fallback_to_raw ? '<span class="badge">RAW-Fallback</span>' : ''}
          ${p.supports_color ? '<span class="badge">Farbe</span>' : '<span class="badge">S/W</span>'}
          ${p.supports_duplex ? '<span class="badge">Duplex</span>' : ''}
          <span class="badge">${escapeHtml(p.discovery_source || (p.manual ? 'manual' : 'auto'))}</span>
        </div>
        ${p.snmp && p.snmp.status ? `<div class="meta">SNMP-Status: ${escapeHtml(p.snmp.status)}</div>` : ''}
        ${tonerHtml}
        <div class="actions">
          <button class="btn primary" onclick="quickTestPrint('${escapeHtml(p.id)}')">Testdruck</button>
          <button class="btn danger" onclick="deletePrinter('${escapeHtml(p.id)}')">Entfernen</button>
        </div>
      </div>`;
  }).join('');
}

async function quickTestPrint(id) {
  try {
    await api('/api/testprint', { method: 'POST', body: JSON.stringify({ printer_id: id, options: {} }) });
    toast('Testseite wurde erfolgreich gesendet.');
    await Promise.all([loadJobs(), loadStatus()]);
  } catch (e) {
    toast('Testdruck fehlgeschlagen: ' + e.message, true);
  }
}

async function deletePrinter(id) {
  if (!confirm(`Drucker "${id}" wirklich entfernen?`)) return;
  try {
    await api('/api/printers/' + encodeURIComponent(id), { method: 'DELETE' });
    toast('Drucker entfernt.');
    await Promise.all([loadPrinters(), loadStatus()]);
  } catch (e) {
    toast(e.message, true);
  }
}

async function loadJobs() {
  const list = await api('/api/jobs?limit=100');
  const tbody = $('#jobs-body');
  if (!list || list.length === 0) {
    tbody.innerHTML = `<tr><td colspan="10" class="meta">Noch keine Druckjobs vorhanden.</td></tr>`;
    return;
  }
  const qualityLabel = (q) => q === 5 ? 'Hoch' : q === 3 ? 'Entwurf' : 'Normal';
  tbody.innerHTML = list.map((j) => {
    const o = j.options || {};
    const opts = `${o.copies || 1}x • ${o.color_mode || 'auto'} • ${qualityLabel(o.print_quality)} • ${o.sides === 'one-sided' ? '1-seitig' : 'Duplex'} • ${o.media_source || 'auto'}${o.number_up > 1 ? ` • ${o.number_up}-up` : ''}`;
    const cls = j.status === 'completed' ? 'ok' : j.status === 'failed' ? 'err' : 'warn';
    const dt = new Date(j.created_at).toLocaleString('de-DE');
    let actions = '';
    if (j.status === 'failed' || j.status === 'canceled') {
      actions = `<button class="btn secondary" style="padding:0.25rem 0.5rem;font-size:0.75rem" onclick="retryJob(${j.id})">Retry</button>`;
    } else if (j.status === 'queued' || j.status === 'pending') {
      actions = `<button class="btn danger" style="padding:0.25rem 0.5rem;font-size:0.75rem" onclick="cancelJob(${j.id})">Abbruch</button>`;
    }
    return `<tr>
      <td>#${j.id}</td>
      <td>${escapeHtml(dt)}</td>
      <td>${escapeHtml(j.printer_name || j.printer_id)}</td>
      <td>${escapeHtml(j.name)}${j.attempts > 1 ? ` <span class="meta">(${j.attempts}x)</span>` : ''}${j.error ? `<div class="meta" style="color:#fca5a5">${escapeHtml(j.error)}</div>` : ''}</td>
      <td>${escapeHtml(j.input_format || '-')}</td>
      <td>${escapeHtml(opts)}</td>
      <td>${escapeHtml(j.backend_used || '-')}${j.used_fallback ? ' (Fallback)' : ''}</td>
      <td>${j.duration_ms || 0} ms</td>
      <td><span class="badge ${cls}">${escapeHtml(j.status)}</span></td>
      <td>${actions}</td>
    </tr>`;
  }).join('');
}

async function retryJob(id) {
  try {
    await api(`/api/jobs/${id}/retry`, { method: 'POST' });
    toast(`Job #${id} erneut in die Warteschlange eingereiht.`);
    await Promise.all([loadJobs(), loadStatus()]);
  } catch (e) {
    toast('Retry fehlgeschlagen: ' + e.message, true);
  }
}

async function cancelJob(id) {
  try {
    await api(`/api/jobs/${id}/cancel`, { method: 'POST' });
    toast(`Job #${id} abgebrochen.`);
    await Promise.all([loadJobs(), loadStatus()]);
  } catch (e) {
    toast('Abbruch fehlgeschlagen: ' + e.message, true);
  }
}

async function loadConfig() {
  const cfg = await api('/api/config');
  const f = $('#settings-form');
  f.advertise_airprint.checked = !!cfg.advertise_airprint;
  f.advertise_host.value = cfg.advertise_host || '';
  f.advertise_suffix.value = cfg.advertise_suffix || ' (AirPrint)';
  f.worker_concurrency.value = cfg.worker_concurrency || 2;
  f.max_job_retries.value = cfg.max_job_retries ?? 2;
  f.max_upload_mb.value = cfg.max_upload_mb || 128;
  f.default_backend_mode.value = cfg.default_backend_mode || 'ipp';
  f.default_fallback_raw.checked = !!cfg.default_fallback_raw;
  f.discovery_enabled.checked = !!(cfg.discovery && cfg.discovery.enabled);
  f.discovery_interval.value = (cfg.discovery && cfg.discovery.interval) || '5m';
  f.mdns_enabled.checked = !!(cfg.discovery && cfg.discovery.mdns_enabled);
  f.snmp_enabled.checked = !!(cfg.discovery && cfg.discovery.snmp_enabled);
  f.snmp_subnet.value = (cfg.discovery && cfg.discovery.snmp_subnet) || '';
  f.snmp_community.value = (cfg.discovery && cfg.discovery.snmp_community) || 'public';
  f.max_job_history.value = cfg.max_job_history || 500;
  f.auth_enabled.checked = !!(cfg.auth && cfg.auth.enabled);
  f.auth_username.value = (cfg.auth && cfg.auth.username) || '';
  f.auth_password.value = (cfg.auth && cfg.auth.password) || '';
  f.auth_token.value = (cfg.auth && cfg.auth.token) || '';
}

$$('.tab').forEach((btn) => {
  btn.addEventListener('click', () => {
    $$('.tab').forEach((b) => b.classList.remove('active'));
    $$('.panel').forEach((p) => p.classList.remove('active'));
    btn.classList.add('active');
    $('#tab-' + btn.dataset.tab).classList.add('active');
  });
});

$('#btn-toggle-add').addEventListener('click', () => $('#add-printer-form').classList.toggle('hidden'));
$('#btn-cancel-add').addEventListener('click', () => $('#add-printer-form').classList.add('hidden'));

$('#btn-scan').addEventListener('click', async () => {
  try {
    toast('LAN-Scan gestartet...');
    const res = await api('/api/discovery/scan', { method: 'POST' });
    toast(`Scan fertig: ${res.count} Drucker gefunden.`);
    await Promise.all([loadPrinters(), loadStatus()]);
  } catch (e) {
    toast('Scan fehlgeschlagen: ' + e.message, true);
  }
});

$('#add-printer-form').addEventListener('submit', async (ev) => {
  ev.preventDefault();
  const f = ev.target;
  try {
    await api('/api/printers', {
      method: 'POST',
      body: JSON.stringify({
        name: f.name.value,
        host: f.host.value,
        model: f.model.value,
        location: f.location.value,
        backend_mode: f.backend_mode.value,
        fallback_to_raw: f.fallback_to_raw.checked,
        supports_color: f.supports_color.checked,
        supports_duplex: f.supports_duplex.checked,
        enabled: true,
        ipp_port: 631,
        raw_port: 9100,
        ipp_path: '/ipp/print',
      }),
    });
    f.reset();
    f.classList.add('hidden');
    toast('Drucker gespeichert.');
    await Promise.all([loadPrinters(), loadStatus()]);
  } catch (e) {
    toast(e.message, true);
  }
});

$('#testprint-form').addEventListener('submit', async (ev) => {
  ev.preventDefault();
  const f = ev.target;
  if (!f.printer_id.value) return toast('Bitte zuerst einen Drucker wählen.', true);
  try {
    await api('/api/testprint', {
      method: 'POST',
      body: JSON.stringify({
        printer_id: f.printer_id.value,
        options: {
          media_source: f.media_source.value,
          media: f.media.value,
          color_mode: f.color_mode.value,
          sides: f.sides.value,
          copies: Number(f.copies.value),
          number_up: Number(f.number_up.value),
          print_quality: Number(f.print_quality.value),
        },
      }),
    });
    toast('Testseite wurde erfolgreich gesendet.');
    await Promise.all([loadJobs(), loadStatus()]);
  } catch (e) {
    toast('Testdruck fehlgeschlagen: ' + e.message, true);
  }
});

$('#btn-refresh-jobs').addEventListener('click', loadJobs);
$('#btn-clear-jobs').addEventListener('click', async () => {
  if (!confirm('Job-Historie wirklich leeren?')) return;
  await api('/api/jobs', { method: 'DELETE' });
  toast('Historie geleert.');
  await Promise.all([loadJobs(), loadStatus()]);
});

$('#settings-form').addEventListener('submit', async (ev) => {
  ev.preventDefault();
  const f = ev.target;
  try {
    await api('/api/config', {
      method: 'PUT',
      body: JSON.stringify({
        advertise_airprint: f.advertise_airprint.checked,
        advertise_host: f.advertise_host.value,
        advertise_suffix: f.advertise_suffix.value,
        worker_concurrency: Number(f.worker_concurrency.value),
        max_job_retries: Number(f.max_job_retries.value),
        max_upload_mb: Number(f.max_upload_mb.value),
        default_backend_mode: f.default_backend_mode.value,
        default_fallback_raw: f.default_fallback_raw.checked,
        max_job_history: Number(f.max_job_history.value),
        discovery: {
          enabled: f.discovery_enabled.checked,
          interval: f.discovery_interval.value,
          mdns_enabled: f.mdns_enabled.checked,
          snmp_enabled: f.snmp_enabled.checked,
          snmp_subnet: f.snmp_subnet.value,
          snmp_community: f.snmp_community.value,
          snmp_port: 161,
          filter_vendors: ['lexmark'],
        },
        auth: {
          enabled: f.auth_enabled.checked,
          username: f.auth_username.value,
          password: f.auth_password.value,
          token: f.auth_token.value,
        },
      }),
    });
    toast('Einstellungen live gespeichert.');
    await Promise.all([loadConfig(), loadStatus()]);
  } catch (e) {
    toast(e.message, true);
  }
});

(async () => {
  try {
    await Promise.all([loadStatus(), loadPrinters(), loadJobs(), loadConfig()]);
  } catch (e) {
    toast('Fehler beim Laden: ' + e.message, true);
  }
})();

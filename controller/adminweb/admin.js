'use strict';
const $ = (selector) => document.querySelector(selector);
const casePageSize = 25;
let caseOffset = 0;
let caseFilters = 'status=ACTIVE';
const state = { id: '', csrf: '', role: '', selectedCase: null, caseDetailRequest: 0, caseRequests: 0, records: [], curationKind: '', editingRecord: null, curationRequest: 0, numberOffset: 0, numberQuery: '', numberRequests: 0, numberDetailRequests: 0, staffRequests: 0, feedbackRequests: 0, feedbackOffset: 0, feedbackPageSize: 25, evidenceUrls: [] };
const THEME_KEY = 'calltag_admin_theme';
const tabMeta = {
  cases: ['Antrean kasus', 'Target tinjauan: sanggahan 7 hari, laporan 3 hari.'],
  numbers: ['Reputasi nomor', 'Telusuri reputasi komunitas, tag kontak, dan override resmi.'],
  feedback: ['Feedback & evaluasi', 'Pantau rating, fitur favorit, dan tindak lanjut masukan pengguna.'],
  curation: ['Direktori publik', 'Kelola nomor resmi, posko darurat, dan kanal pengaduan negara.'],
  audit: ['Audit & ekspor', 'Jejak seluruh tindakan staf dan unduhan rekap terkurasi.'],
  staff: ['Keamanan & staf', 'Kelola peran moderator/admin, TOTP, dan kata sandi akun.']
};
function applyTheme(theme) {
  const next = theme === 'dark' ? 'dark' : 'light';
  document.documentElement.dataset.theme = next;
  const meta = document.querySelector('meta[name="theme-color"]');
  if (meta) meta.setAttribute('content', next === 'dark' ? '#0C1113' : '#0F766E');
  document.querySelectorAll('.theme-toggle').forEach(btn => {
    btn.setAttribute('aria-pressed', String(next === 'dark'));
    btn.textContent = next === 'dark' ? 'Mode terang' : 'Mode gelap';
  });
}
function initTheme() {
  let saved = '';
  try { saved = localStorage.getItem(THEME_KEY) || ''; } catch {}
  if (saved === 'dark' || saved === 'light') {
    applyTheme(saved);
  } else {
    applyTheme(window.matchMedia?.('(prefers-color-scheme: dark)').matches ? 'dark' : 'light');
  }
  document.querySelectorAll('.theme-toggle').forEach(btn => {
    btn.addEventListener('click', () => {
      const next = document.documentElement.dataset.theme === 'dark' ? 'light' : 'dark';
      applyTheme(next);
      try { localStorage.setItem(THEME_KEY, next); } catch {}
    });
  });
}
initTheme();
function setCaseDetailOpen(open, activeId = '') {
  const detail = $('#case-detail');
  if (detail) detail.hidden = !open;
  $('#cases-split')?.classList.toggle('has-detail', Boolean(open));
  document.querySelectorAll('#case-rows tr[data-case-id]').forEach(tr => {
    tr.classList.toggle('is-selected', Boolean(open && activeId && tr.dataset.caseId === activeId));
  });
}
let statusTimer = null;
function revokeEvidenceUrls() {
  for (const url of state.evidenceUrls) URL.revokeObjectURL(url);
  state.evidenceUrls = [];
}
function node(tag, text, className) { const el = document.createElement(tag); if (text !== undefined) el.textContent = String(text ?? '—'); if (className) el.className = className; return el; }
function status(message, error = false) {
  const el = $('#status');
  clearTimeout(statusTimer);
  el.textContent = message;
  el.setAttribute('role', error ? 'alert' : 'status');
  el.classList.toggle('error', error);
  el.hidden = false;
  if (!error) statusTimer = setTimeout(() => { el.hidden = true; }, 6000);
}
function clearStatus() { clearTimeout(statusTimer); $('#status').hidden = true; }
$('#status').addEventListener('click', clearStatus);
async function api(path, { includeHeaders = false, ...options } = {}) {
  const headers = new Headers(options.headers || {});
  if (options.body && !(options.body instanceof FormData)) headers.set('Content-Type', 'application/json');
  if (options.method && !['GET', 'HEAD'].includes(options.method)) headers.set('X-CSRF-Token', state.csrf);
  const response = await fetch('/api/v1/admin' + path, { ...options, headers, credentials: 'same-origin', cache: 'no-store' });
  const payload = await response.json().catch(() => ({}));
  if (!response.ok || payload.success === false) {
    if (response.status === 403 && path !== '/login') await restoreSession(false);
    const err = new Error(payload.message || `Permintaan gagal (${response.status}).`);
    err.status = response.status;
    throw err;
  }
  return includeHeaders ? { data: payload.data, headers: response.headers } : payload.data;
}
async function action(button, task) { clearStatus(); const old = button?.disabled; if (button) button.disabled = true; try { await task(); } catch (error) { status(error.message || 'Permintaan gagal.', true); } finally { if (button) button.disabled = old; } }
function items(data) { return Array.isArray(data) ? data : (data?.items || data?.records || []); }
function date(value) { if (!value) return '—'; const d = new Date(value); return Number.isNaN(d.valueOf()) ? String(value) : d.toLocaleString('id-ID'); }
function calendarDate(value) {
  const d = new Date(value);
  return Number.isNaN(d.valueOf()) ? String(value) : d.toLocaleDateString('id-ID', { dateStyle: 'long', timeZone: 'UTC' });
}
function tab(name) {
  document.querySelectorAll('[id^="tab-"]').forEach(el => { el.hidden = el.id !== `tab-${name}`; });
  document.querySelectorAll('[data-tab]').forEach(el => { if (el.dataset.tab === name) el.setAttribute('aria-current', 'page'); else el.removeAttribute('aria-current'); });
  const [title, subtitle] = tabMeta[name] || tabMeta.cases;
  const titleEl = $('#page-title');
  const subtitleEl = $('#page-subtitle');
  if (titleEl) titleEl.textContent = title;
  if (subtitleEl) subtitleEl.textContent = subtitle;
}
function setSession(session) {
  state.id = session?.id || ''; state.csrf = session?.csrf_token || ''; state.role = session?.role || '';
  $('#login-panel').hidden = !!session; $('#workspace').hidden = !session; $('#logout').hidden = !session;
  $('#identity').hidden = !session;
  $('#identity').textContent = session ? `@${session.username || ''} · ${session.role}` : '';
  document.querySelectorAll('[data-admin]').forEach(el => { el.hidden = state.role !== 'ADMIN'; });
  if (state.role !== 'ADMIN') {
    resetAudit();
    state.records = [];
    state.curationKind = '';
    closeEditor();
    $('#curation-list').replaceChildren();
    $('#curation-count').textContent = '';
    $('#staff-rows').replaceChildren();
    $('#staff-totp-output').hidden = true;
    const activeTab = document.querySelector('[data-tab][aria-current="page"]')?.dataset.tab;
    if (activeTab === 'curation' || activeTab === 'audit') tab('cases');
  }
  if (!session) {
    revokeEvidenceUrls();
    state.caseRequests++;
    caseOffset = 0;
    caseFilters = 'status=ACTIVE';
    $('#filter-form').reset();
    $('#case-pagination').hidden = true;
    $('#report-rows').replaceChildren();
    $('#report-count').textContent = '';
    $('#metrics').replaceChildren();
    $('#case-count').textContent = '';
    $('#case-evidence').replaceChildren();
    $('#related-reports').replaceChildren();
    $('#case-audit').replaceChildren();
    $('#decision-form').reset();
    $('#decision-conflict').hidden = true;
    $('#import-form').reset();
    $('#import-result').textContent = '';
    $('#number-form').reset();
    $('#number-count').textContent = '';
    $('#curation-search').value = '';
    $('#password-form').reset();
    $('#create-staff-form').reset();
    $('#feedback-filter-form').reset();
    $('#feedback-metrics').replaceChildren();
    $('#feedback-breakdown').replaceChildren();
    $('#feedback-rows').replaceChildren();
    $('#feedback-count').textContent = '';
    $('#feedback-pagination').hidden = true;
    state.feedbackRequests++;
    state.feedbackOffset = 0;
    if ($('#evidence-lightbox').open) $('#evidence-lightbox').close();
  }
  if (!session) { state.caseDetailRequest++; state.selectedCase = null; state.records = []; state.curationKind = ''; state.curationRequest++; closeEditor(); setCaseDetailOpen(false); $('#case-rows').replaceChildren(); $('#audit-rows').replaceChildren(); $('#curation-list').replaceChildren(); $('#number-result').replaceChildren(); $('#number-result').hidden = true; $('#number-rows').replaceChildren(); state.numberRequests++; state.numberDetailRequests++; state.staffRequests++; tab('cases'); }
}
async function restoreSession(load = true) {
  try { const res = await fetch('/api/v1/admin/auth/session', { credentials: 'same-origin', cache: 'no-store' }); if (!res.ok) { setSession(null); return; } const body = await res.json(); setSession(body.data); } catch { setSession(null); return; }
  if (load) await action(null, loadCases);
}
$('#login-form').addEventListener('submit', event => { event.preventDefault(); const form = event.currentTarget; action(form.querySelector('button'), async () => { const data = await api('/login', { method: 'POST', body: JSON.stringify(Object.fromEntries(new FormData(form))) }); form.reset(); setSession(data); if (!state.csrf) await restoreSession(false); await loadCases(); }); });
$('#logout').addEventListener('click', event => action(event.currentTarget, async () => { await api('/logout', { method: 'POST', body: '{}' }); setSession(null); status('Sesi staf ditutup.'); }));
$('#refresh').addEventListener('click', event => {
  const current = document.querySelector('[data-tab][aria-current="page"]').dataset.tab;
  const load = { cases: loadCases, numbers: loadNumbers, feedback: loadFeedback, curation: loadCuration, audit: loadAudit, staff: loadStaff };
  action(event.currentTarget, () => load[current]());
});
document.querySelectorAll('[data-tab]').forEach(button => button.addEventListener('click', () => action(button, async () => { tab(button.dataset.tab); if (button.dataset.tab === 'cases') await loadCases(); if (button.dataset.tab === 'numbers') await loadNumbers(); if (button.dataset.tab === 'feedback') await loadFeedback(); if (button.dataset.tab === 'audit') await loadAudit(); if (button.dataset.tab === 'curation') await loadCuration(); if (button.dataset.tab === 'staff') await loadStaff(); })));
const caseFilterForm = $('#filter-form');
function applyCaseFilters() {
  return loadCases(0, new URLSearchParams(new FormData(caseFilterForm)).toString());
}
caseFilterForm.addEventListener('submit', event => {
  event.preventDefault();
  action(caseFilterForm.querySelector('button'), applyCaseFilters);
});
$('#case-prev').addEventListener('click', () => action(null, () => loadCases(Math.max(0, caseOffset - casePageSize))));
$('#case-next').addEventListener('click', () => action(null, () => loadCases(caseOffset + casePageSize)));
const caseTypes = { DISPUTE: 'Sanggahan', REPORT_REVIEW: 'Laporan' };
function caseTypeLabel(item) { return item.danger_review ? 'Verifikasi bahaya' : (caseTypes[item.type] || item.type); }
const caseStatuses = { OPEN: 'Baru', UNDER_REVIEW: 'Ditinjau', NEEDS_INFO: 'Pemeriksaan lanjutan', PROCESSING: 'Diproses', ACCEPTED: 'Diterima', REJECTED: 'Ditolak' };
const caseStatusTiers = { OPEN: 'tier-neutral', UNDER_REVIEW: 'tier-suspicious', NEEDS_INFO: 'tier-spam', PROCESSING: 'tier-suspicious', ACCEPTED: 'tier-clean', REJECTED: 'tier-danger' };
const reportStatuses = { VALIDATED: 'Tercatat', PENDING_MOD: 'Menunggu moderasi', REJECTED: 'Ditolak' };
const reportStatusTiers = { VALIDATED: 'tier-clean', PENDING_MOD: 'tier-suspicious', REJECTED: 'tier-danger' };
const activeStatuses = new Set(['OPEN', 'UNDER_REVIEW', 'NEEDS_INFO', 'PROCESSING']);
function deadlineLabel(deadline, now) {
  const timestamp = Date.parse(deadline);
  if (!Number.isFinite(timestamp)) return null;
  const remaining = timestamp - now;
  const hours = Math.floor(Math.abs(remaining) / 3600000);
  const days = Math.floor(hours / 24);
  const duration = hours ? [days && `${days} hari`, hours % 24 && `${hours % 24} jam`].filter(Boolean).join(' ') : 'kurang dari 1 jam';
  const label = node('time', remaining < 0 ? `Lewat target ${duration}` : `Sisa ${duration}`, remaining < 0 ? 'case-age overdue' : 'case-age');
  label.dateTime = deadline;
  label.title = `Tenggat ${date(deadline)}`;
  return label;
}
async function loadCases(offset = caseOffset, filters = caseFilters) {
  const request = ++state.caseRequests;
  if (offset !== caseOffset || filters !== caseFilters) {
    state.caseDetailRequest++;
    state.selectedCase = null;
    setCaseDetailOpen(false);
  }
  const query = new URLSearchParams(filters);
  query.set('offset', offset);
  query.set('limit', casePageSize);
  const data = await api('/cases?' + query); const summary = data?.summary || {};
  if (request !== state.caseRequests || !state.role) return;
  const cases = items(data);
  const total = data.total ?? cases.length;
  if (offset > 0 && offset >= total) {
    return loadCases(Math.max(0, Math.floor((total - 1) / casePageSize) * casePageSize), filters);
  }
  caseOffset = offset;
  caseFilters = filters;
  const metrics = [
    ['queue_count', 'Kasus aktif'],
    ['overdue_disputes', 'Sanggahan lewat 7 hari', 'DISPUTE'],
    ['overdue_reports', 'Laporan lewat 3 hari', 'REPORT_REVIEW'],
    ['reports_24h', 'Laporan 24 jam'],
    ['total_users', 'Pengguna terdaftar'],
    ['contact_sync_users', 'Aktif sinkron kontak'],
    ['unique_contact_phones', 'Nomor bertag kontak'],
    ['active_verified_count', 'Nomor resmi aktif']
  ];
  $('#metrics').replaceChildren(...metrics.map(([key, label, type]) => {
    const card = node(type ? 'button' : 'div', undefined, type ? 'metric quiet' : 'metric');
    card.append(node('strong', summary[key] ?? '—'), node('span', label));
    if (type) {
      card.type = 'button';
      card.setAttribute('aria-controls', 'case-rows');
      card.addEventListener('click', () => {
        caseFilterForm.reset();
        caseFilterForm.elements.status.value = 'ACTIVE';
        caseFilterForm.elements.type.value = type;
        caseFilterForm.elements.overdue.checked = true;
        $('#case-list-title').focus();
        action(null, applyCaseFilters);
      });
    }
    return card;
  }));
  const reports = data?.recent_reports || [];
  const totalReports = summary.reports_24h ?? reports.length;
  $('#report-count').textContent = `${reports.length} dari ${totalReports} laporan ditampilkan${totalReports > reports.length ? ' (100 laporan terbaru)' : ''}`;
  const reportRows = reports.map(report => {
    const row = node('tr');
    const control = node('td');
    const button = node('button', 'Lihat detail', 'quiet');
    button.type = 'button';
    button.addEventListener('click', () => action(button, async () => {
      tab('numbers');
      await loadNumbers();
      await openNumber(report.phone_e164);
    }));
    control.append(button);
    if (report.review_case_id) {
      const review = node('button', 'Tinjau laporan', 'quiet');
      review.type = 'button';
      review.addEventListener('click', () => action(review, () => openCase(report.review_case_id)));
      control.append(review);
    }
    const statusCell = node('td');
    statusCell.append(node('span', reportStatuses[report.status] || report.status, `ct-badge ${reportStatusTiers[report.status] || 'tier-neutral'}`));
    row.append(node('td', report.phone_e164), node('td', report.custom_tag || report.category_code),
      statusCell, node('td', date(report.created_at)), control);
    return row;
  });
  if (!reportRows.length) { const row = node('tr'); const cell = node('td', 'Belum ada laporan dalam 24 jam terakhir.'); cell.colSpan = 5; row.append(cell); reportRows.push(row); }
  $('#report-rows').replaceChildren(...reportRows);
  $('#case-count').textContent = cases.length ? `Kasus ${offset + 1}–${offset + cases.length} dari ${total}` : '0 kasus';
  const hasNext = offset + cases.length < total;
  $('#case-pagination').hidden = !offset && !hasNext;
  $('#case-prev').disabled = offset === 0;
  $('#case-next').disabled = !hasNext;
  const now = Date.now();
  const selectedKey = state.selectedCase ? (state.selectedCase.dispute_id || state.selectedCase.id) : '';
  const rows = cases.map(item => {
    const row = node('tr'); const key = item.dispute_id || item.id;
    row.dataset.caseId = key;
    if (selectedKey && key === selectedKey && !$('#case-detail').hidden) row.classList.add('is-selected');
    const target = node('td'); target.append(node('div', item.phone_e164), node('small', key));
    const control = node('td'); const button = node('button', 'Tinjau', 'quiet'); button.addEventListener('click', () => action(button, () => openCase(key))); control.append(button);
    const submitted = item.submitted_at || item.created_at;
    const timing = node('td', date(submitted));
    if (activeStatuses.has(item.status)) {
      const deadline = deadlineLabel(item.deadline_at, now);
      if (deadline) timing.append(deadline);
    }
    const cell = node('td');
    cell.append(node('span', caseStatuses[item.status] || item.status, `case-status ${caseStatusTiers[item.status] || 'tier-neutral'}`));
    row.append(target, node('td', caseTypeLabel(item)), cell, timing, control); return row;
  });
  if (!rows.length) { const row = node('tr'); const cell = node('td', 'Tidak ada kasus untuk filter ini.'); cell.colSpan = 5; row.append(cell); rows.push(row); }
  $('#case-rows').replaceChildren(...rows);
}
async function openCase(id) {
  const request = ++state.caseDetailRequest;
  revokeEvidenceUrls();
  state.selectedCase = null;
  setCaseDetailOpen(false);
  $('#decision-conflict').hidden = true;
  $('#related-reports').replaceChildren();
  const data = await api('/cases/' + encodeURIComponent(id)); const item = data?.case || data;
  if (request !== state.caseDetailRequest || !state.role) return;
  state.selectedCase = item; $('#case-title').textContent = `${caseTypeLabel(item)} · ${item.phone_e164}`;
  const detail = $('#case-evidence'); detail.replaceChildren();
  for (const [label, value] of [
    ['ID kasus', item.dispute_id || item.id],
    ['Status', caseStatuses[item.status] || item.status],
    ['Versi', item.version],
    ['Diajukan', date(item.submitted_at)],
    ['Tenggat SLA', date(item.deadline_at)],
    ['Alasan / konteks kasus', item.reason],
    ['Nama layanan/pemilik', item.owner_name],
    ['Kontak pemohon', item.contact_ref],
    ['Hasil sebelumnya', item.resolution_notes]
  ]) detail.append(node('dt', label), node('dd', value));
  const phone = data.phone;
  for (const [label, value] of [
    ['Reputasi saat ini', reputationLabels[phone?.reputation_level] || 'Belum ada data'],
    ['Skor risiko', phone?.risk_score ?? '—'],
    ['Pelapor unik', phone?.unique_reporters ?? '—'],
    ['Jumlah laporan', phone?.total_reports ?? '—']
  ]) detail.append(node('dt', label), node('dd', value));
  const evidence = $('#related-reports');
  const allReports = data.reports || [];
  const evidenceCounts = new Map();
  for (const report of allReports) {
    if (report.has_evidence && report.evidence_hash) {
      evidenceCounts.set(report.evidence_hash, (evidenceCounts.get(report.evidence_hash) || 0) + 1);
    }
  }
  const singleReport = item.report_id && !/^0+$/.test(item.report_id);
  const related = singleReport ? allReports.filter(report => report.id === item.report_id) : allReports;
  evidence.replaceChildren(node('h3', singleReport ? 'Laporan yang diputuskan' : 'Laporan terkait'));
  if (phone?.is_whitelisted_verified) {
    evidence.append(node('p', 'Nomor ini berstatus terverifikasi resmi — konfirmasi bahaya penipuan diblokir otomatis.', 'verified-banner'));
  }
  if (!related.length) evidence.append(node('p', 'Belum ada laporan terkait.'));
  function reportEntry(report) {
    const entry = node('article', undefined, 'case-report');
    entry.append(node('h4', report.custom_tag || report.tag_name || report.category_code),
      node('p', [reportStatuses[report.status] || report.status, report.call_type, `Dikirim ${date(report.created_at)}`].filter(Boolean).join(' · '), 'muted'),
      node('p', report.occurred_on ? `Kejadian ${calendarDate(report.occurred_on)}` : 'Tanggal kejadian tidak dicantumkan.', 'muted'),
      node('p', report.comment || 'Tanpa uraian kejadian.', 'report-comment'));
    if (report.has_evidence) {
      const count = evidenceCounts.get(report.evidence_hash);
      if (count > 1) entry.append(node('p', `Tangkapan layar identik muncul pada ${count} laporan untuk nomor ini. Periksa konteks setiap laporan.`));
      entry.append(reportEvidencePreview(report.id, report.evidence_hash, report.custom_tag || report.category_code));
    } else {
      entry.append(node('p', 'Tanpa tangkapan layar.', 'muted'));
    }
    return entry;
  }
  evidence.append(...related.map(reportEntry));
  if (singleReport && allReports.length > related.length) {
    const history = node('details');
    history.append(node('summary', 'Riwayat laporan lain pada nomor ini'),
      ...allReports.filter(report => report.id !== item.report_id).map(reportEntry));
    evidence.append(history);
  }
  const decisions = $('#case-audit');
  const events = (data.audit || []).map(entry => {
    const row = node('li');
    row.append(node('strong', caseAuditActions[entry.action] || entry.action), node('small', date(entry.created_at)));
    if (entry.reason) row.append(node('p', entry.reason));
    appendVerificationDetails(row, entry);
    return row;
  });
  const list = node('ul');
  list.append(...events);
  decisions.replaceChildren(events.length ? list : node('p', 'Belum ada keputusan yang dicatat.', 'muted'));
  $('#decision-form').reset();
  const isOpen = ['OPEN', 'UNDER_REVIEW', 'NEEDS_INFO'].includes(item.status);
  $('#decision-form').hidden = !isOpen;
  const confirmOpt = $('#decision-form option[value="CONFIRM_DANGER"]');
  if (confirmOpt) { confirmOpt.hidden = !item.danger_review; confirmOpt.disabled = !item.danger_review; }
  const acceptOpt = $('#decision-form option[value="ACCEPT"]');
  acceptOpt.disabled = !!item.danger_review; acceptOpt.hidden = !!item.danger_review;
  acceptOpt.textContent = item.type === 'DISPUTE' ? 'Terima sanggahan' : 'Setujui laporan';
  $('#defer-danger').hidden = !item.danger_review;
  updateDecisionForm(item);
  $('#reason-audience').textContent = item.type === 'DISPUTE'
    ? 'Pemohon dengan akses pelacakan dapat membaca alasan ini.'
    : 'Alasan ini disimpan dalam audit staf.';
  setCaseDetailOpen(true, item.dispute_id || item.id || id);
  $('#case-title').focus();
}
$('#close-case-detail').addEventListener('click', () => {
  state.caseDetailRequest++;
  state.selectedCase = null;
  revokeEvidenceUrls();
  setCaseDetailOpen(false);
  $('#case-list-title').focus();
});
function openEvidenceLightbox(objectUrl, label, hash) {
  const dlg = $('#evidence-lightbox');
  $('#lightbox-title').textContent = label ? `Bukti · ${label}` : 'Pratinjau bukti gambar';
  $('#lightbox-image').src = objectUrl;
  $('#lightbox-meta').textContent = hash ? `SHA-256: ${hash} · Metadata EXIF telah dibersihkan` : 'Metadata EXIF telah dibersihkan';
  if (!dlg.open) dlg.showModal();
}
$('#close-lightbox').addEventListener('click', () => { $('#evidence-lightbox').close(); });
function reportEvidencePreview(reportID, hash = '', label = '') {
  const details = node('details');
  details.append(node('summary', 'Lihat tangkapan layar'));
  let loaded = false;
  async function fetchPreview(host) {
    host.replaceChildren();
    const msg = node('p', 'Memuat tangkapan layar…', 'muted');
    msg.setAttribute('role', 'status');
    host.append(msg);
    const url = '/api/v1/admin/reports/' + encodeURIComponent(reportID) + '/evidence';
    try {
      const res = await fetch(url, { credentials: 'same-origin', cache: 'no-store' });
      if (res.status === 403) {
        await restoreSession(false);
        throw new Error('Sesi staf berakhir. Masuk kembali untuk melihat lampiran.');
      }
      if (res.status === 404) {
        throw new Error('Lampiran sudah dibersihkan sesuai retensi otomatis atau pelapor telah menghapus akunnya.');
      }
      if (!res.ok) throw new Error(`Gagal memuat lampiran (${res.status}).`);
      const blob = await res.blob();
      const objUrl = URL.createObjectURL(blob);
      state.evidenceUrls.push(objUrl);
      const image = node('img');
      image.alt = label ? `Tangkapan layar bukti untuk ${label}` : 'Tangkapan layar yang dilampirkan pelapor';
      image.src = objUrl;
      image.addEventListener('click', () => openEvidenceLightbox(objUrl, label, hash));
      const controls = node('div', undefined, 'actions');
      const zoomBtn = node('button', 'Perbesar (Lightbox)', 'quiet');
      zoomBtn.type = 'button';
      zoomBtn.addEventListener('click', () => openEvidenceLightbox(objUrl, label, hash));
      const fullSize = node('a', 'Buka tab baru');
      fullSize.href = url;
      fullSize.target = '_blank';
      fullSize.rel = 'noopener';
      controls.append(zoomBtn, fullSize);
      host.replaceChildren(image, controls);
      if (hash) host.append(node('p', `SHA-256: ${hash.slice(0, 16)}…`, 'muted'));
      loaded = true;
    } catch (err) {
      const errText = node('p', err.message || 'Tangkapan layar gagal dimuat.', 'preview-error');
      errText.setAttribute('role', 'alert');
      const retry = node('button', 'Coba muat ulang', 'quiet');
      retry.type = 'button';
      retry.addEventListener('click', () => fetchPreview(host));
      host.replaceChildren(errText, retry);
    }
  }
  const host = node('div');
  details.append(host);
  details.addEventListener('toggle', () => {
    if (!details.isConnected || !details.open || loaded) return;
    fetchPreview(host);
  });
  return details;
}
function decisionImpact(item, outcome) {
  if (outcome === 'CONFIRM_DANGER') return `Konfirmasi label bahaya penipuan untuk ${item.phone_e164}. Label ini digunakan oleh proteksi panggilan di aplikasi.`;
  if (outcome === 'NEEDS_INFO') return 'Kasus tetap terbuka untuk pemeriksaan lanjutan.';
  if (outcome === 'ACCEPT') return item.type === 'DISPUTE'
    ? 'Laporan hingga waktu pengajuan sanggahan dikeluarkan dari perhitungan reputasi, dan tag buku kontak komunitas pada nomor ini ikut disembunyikan serta dikunci.'
    : 'Laporan disetujui dan reputasi nomor dihitung ulang.';
  if (outcome === 'REJECT') return item.type === 'DISPUTE' ? 'Sanggahan ditolak.' :
    item.danger_review ? 'Usulan konfirmasi bahaya ditolak.' : 'Laporan ditolak dan dikeluarkan dari perhitungan reputasi.';
  return '';
}
function updateDecisionForm(item) {
  const outcome = $('#decision-form').elements.outcome.value;
  const fields = $('#danger-verification');
  fields.hidden = fields.disabled = outcome !== 'CONFIRM_DANGER';
  $('#decision-impact').textContent = decisionImpact(item, outcome);
}
$('#decision-form select[name="outcome"]').addEventListener('change', () => {
  if (state.selectedCase) updateDecisionForm(state.selectedCase);
});
$('#defer-danger').addEventListener('click', () => {
  if (!state.selectedCase) return;
  const form = $('#decision-form');
  form.elements.outcome.value = 'NEEDS_INFO';
  updateDecisionForm(state.selectedCase);
  form.elements.reason.focus();
});
$('#reload-conflict-case').addEventListener('click', () => {
  if (!state.selectedCase) return;
  const id = state.selectedCase.dispute_id || state.selectedCase.id;
  action($('#reload-conflict-case'), () => openCase(id));
});
$('#decision-form').addEventListener('submit', event => {
  event.preventDefault();
  const form = event.currentTarget;
  const current = state.selectedCase;
  if (!current || !form.reportValidity()) return;
  const input = Object.fromEntries(new FormData(form));
  if (input.outcome === 'CONFIRM_DANGER') {
    const notes = input.verification_notes.trim().replace(/\s+/g, ' ');
    const reason = input.reason.trim().replace(/\s+/g, ' ');
    if (Array.from(notes).length < 30 || notes.toLowerCase() === reason.toLowerCase()) {
      status('Isi catatan verifikasi minimal 30 karakter dan gunakan catatan yang berbeda dari alasan keputusan.', true);
      form.elements.verification_notes.focus();
      return;
    }
    if (!confirm(decisionImpact(current, input.outcome))) return;
  }
  $('#decision-conflict').hidden = true;
  action(form.querySelector('button[type="submit"]'), async () => {
    input.version = current.version;
    try {
      await api('/cases/' + encodeURIComponent(current.dispute_id || current.id), { method: 'PATCH', body: JSON.stringify(input) });
    } catch (err) {
      if (err.status === 409) {
        $('#decision-conflict-text').textContent = err.message;
        $('#decision-conflict').hidden = false;
      }
      throw err;
    }
    if (state.selectedCase === current) setCaseDetailOpen(false);
    await loadCases();
    status('Keputusan disimpan.');
  });
});

const reputationLabels = { CLEAN: 'Bersih', SUSPICIOUS: 'Mencurigakan', SPAM: 'Spam', DANGER_SCAM: 'Bahaya penipuan' };
const reputationTiers = { CLEAN: 'tier-clean', SUSPICIOUS: 'tier-suspicious', SPAM: 'tier-spam', DANGER_SCAM: 'tier-danger' };
function maskedPhone(value) {
  return value.length > 8 ? value.slice(0, 5) + '••••' + value.slice(-4) : value;
}
async function loadNumbers(offset = state.numberOffset, search = state.numberQuery) {
  const request = ++state.numberRequests;
  const params = new URLSearchParams(search);
  params.set('offset', offset);
  const data = await api('/numbers?' + params);
  if (request !== state.numberRequests || !state.role) return;
  state.numberOffset = offset;
  state.numberQuery = search;
  state.numberDetailRequests++;
  const detail = $('#number-result');
  detail.hidden = true;
  detail.replaceChildren();
  const entries = items(data);
  $('#number-count').textContent = entries.length ? `Menampilkan entri ${offset + 1}–${offset + entries.length}` : 'Tidak ada hasil untuk pencarian ini.';
  $('#number-pagination').hidden = !offset && !data.more;
  $('#number-prev').disabled = offset === 0;
  $('#number-next').disabled = !data.more;
  $('#number-rows').replaceChildren(...entries.map(entry => {
    const button = node('button', 'Lihat detail', 'quiet');
    button.type = 'button';
    button.setAttribute('aria-label', 'Lihat detail ' + maskedPhone(entry.phone_e164));
    button.addEventListener('click', () => action(button, () => openNumber(entry.phone_e164)));
    const actions = node('td');
    actions.append(button);
    const row = node('tr');
    const label = entry.top_community_label || entry.tags?.[0]?.tag || entry.primary_category_label;
    const contactLabel = entry.contact_tags_suppressed
      ? 'Dikunci'
      : (entry.contact_tag_count > 0 ? `${entry.contact_tag_count} penyimpan` : '—');
    const repCell = node('td');
    if (entry.reputation_level && reputationLabels[entry.reputation_level]) {
      repCell.append(node('span', reputationLabels[entry.reputation_level], `ct-badge ${reputationTiers[entry.reputation_level] || 'tier-neutral'}`));
    } else {
      repCell.textContent = '—';
    }
    row.append(
      node('td', maskedPhone(entry.phone_e164)),
      node('td', label || '—'),
      repCell,
      node('td', entry.total_reports ?? 0),
      node('td', contactLabel),
      actions
    );
    return row;
  }));
}
async function openNumber(number) {
  const request = ++state.numberDetailRequests;
  revokeEvidenceUrls();
  const data = await api('/numbers/' + encodeURIComponent(number));
  if (request !== state.numberDetailRequests || !state.role) return;
  const detail = $('#number-result');
  const phone = data.phone || {};
  const verified = data.verified;
  const title = node('h3', number);
  title.tabIndex = -1;
  detail.replaceChildren(title);
  if (verified) {
    detail.append(node('p', `Nomor terverifikasi resmi: ${verified.display_label} (${verified.kind}) · Berlaku sampai ${date(verified.expires_at)}`, 'verified-banner'));
  }
  const summary = node('dl');
  for (const [label, value] of [
    ['Reputasi', reputationLabels[phone.reputation_level] || '—'],
    ['Skor risiko', phone.risk_score ?? '—'],
    ['Kategori', phone.primary_category_label || '—'],
    ['Pelapor unik / total', `${phone.unique_reporters ?? 0} unik / ${phone.total_reports ?? 0} total`],
    ['Penyimpan buku kontak', `${data.contact_tag_count ?? 0} orang` + (data.contact_tags_suppressed ? ' (Disembunyikan / dikunci)' : '')],
    ['Daftar hitam resmi', phone.is_official_blacklisted ? 'Aktif' : 'Tidak'],
    ['Konfirmasi bahaya moderator', phone.moderator_confirmed_danger ? `Aktif (${date(phone.moderator_confirmed_at)})` : 'Tidak'],
    ['Terakhir dilaporkan', date(phone.last_reported_at)]
  ]) summary.append(node('dt', label), node('dd', value));
  detail.append(summary);

  if (state.role === 'ADMIN') {
    const box = node('section', undefined, 'override-panel');
    box.append(node('h4', 'Override reputasi nomor (khusus ADMIN)'));
    const form = node('form');
    const fields = node('div', undefined, 'curation-fields');
    const actLabel = node('label', 'Tindakan');
    const actSelect = node('select');
    actSelect.name = 'action';
    for (const [val, txt] of [
      ['SET_BLACKLIST', 'Tandai Daftar Hitam Resmi (DANGER_SCAM)'],
      ['CLEAR_BLACKLIST', 'Cabut Daftar Hitam Resmi'],
      ['REVOKE_DANGER', 'Cabut Konfirmasi Bahaya Moderator'],
      ['CLEAR_CONTACT_TAGS', 'Hapus & Kunci Tag Kontak Komunitas'],
      ['UNSUPPRESS_CONTACT_TAGS', 'Buka Kunci Tag Kontak Komunitas'],
      ['RECOMPUTE', 'Hitung Ulang Reputasi & Sinkronkan']
    ]) {
      const opt = node('option', txt);
      opt.value = val;
      if (val === 'SET_BLACKLIST' && verified) opt.disabled = true;
      if (val === 'UNSUPPRESS_CONTACT_TAGS' && !data.contact_tags_suppressed) opt.disabled = true;
      actSelect.append(opt);
    }
    actLabel.append(actSelect);
    const reasonLabel = node('label', 'Alasan & dasar override');
    const reasonInput = node('input');
    reasonInput.name = 'reason';
    reasonInput.required = true;
    reasonInput.maxLength = 1000;
    reasonInput.placeholder = 'Contoh: Surat resmi Komdigi / koreksi konfirmasi keliru';
    reasonLabel.append(reasonInput);
    fields.append(actLabel, reasonLabel);
    const actions = node('div', undefined, 'actions');
    const submitBtn = node('button', 'Terapkan override', 'danger');
    submitBtn.type = 'submit';
    actions.append(submitBtn);
    form.append(fields, actions);
    form.addEventListener('submit', ev => {
      ev.preventDefault();
      const act = actSelect.value;
      const reason = reasonInput.value.trim();
      if (!reason) return;
      if (!confirm(`Terapkan override ${act} pada ${number}? Perubahan akan dicatat ke audit dan disinkronkan ke perangkat Android.`)) return;
      action(submitBtn, async () => {
        await api('/numbers/' + encodeURIComponent(number) + '/override', {
          method: 'POST',
          body: JSON.stringify({ action: act, reason })
        });
        status('Override reputasi nomor berhasil diterapkan.');
        await loadNumbers();
        await openNumber(number);
      });
    });
    box.append(form);
    detail.append(box);
  }

  detail.append(node('h4', 'Tag buku kontak komunitas'));
  if (data.contact_tags_suppressed) {
    detail.append(node('p', 'Tag buku kontak pada nomor ini telah disembunyikan & dikunci oleh moderasi.', 'muted'));
  } else if (data.contact_tags?.length) {
    const cTags = node('ul');
    cTags.append(...data.contact_tags.map(tag => node('li', `${tag.tag} · ${tag.count} penyimpan`)));
    detail.append(cTags);
  } else {
    detail.append(node('p', 'Belum ada tag dari buku kontak.', 'muted'));
  }

  detail.append(node('h4', 'Tag komunitas (laporan)'));
  if (phone.tags?.length) {
    const tags = node('ul');
    tags.append(...phone.tags.map(tag => node('li', `${tag.tag} · ${tag.count} suara`)));
    detail.append(tags);
  } else {
    detail.append(node('p', 'Belum ada tag komunitas.', 'muted'));
  }
  detail.append(node('h4', 'Laporan dan bukti'));
  const reportsList = data.reports || [];
  if (reportsList.length) {
    for (const report of reportsList) {
      const art = node('article', undefined, 'case-report');
      art.append(
        node('h4', report.custom_tag || report.tag_name || report.category_code),
        node('p', [reportStatuses[report.status] || report.status, report.call_type, date(report.created_at)].filter(Boolean).join(' · '), 'muted'),
        node('p', report.occurred_on ? `Kejadian ${calendarDate(report.occurred_on)}` : 'Tanggal kejadian tidak dicantumkan.', 'muted'),
        node('p', report.comment || 'Tanpa uraian kejadian.', 'report-comment')
      );
      if (report.has_evidence) {
        art.append(reportEvidencePreview(report.id, report.evidence_hash, report.custom_tag || report.category_code));
      }
      detail.append(art);
    }
  } else {
    detail.append(node('p', 'Belum ada laporan.', 'muted'));
  }
  detail.append(node('h4', 'Kasus moderasi'));
  const casesUl = node('ul');
  for (const item of data.cases || []) {
    const line = node('li');
    const link = node('button', `Tinjau ${caseTypeLabel(item)} · ${caseStatuses[item.status] || item.status}`, 'quiet');
    link.type = 'button';
    link.addEventListener('click', () => action(link, async () => {
      tab('cases');
      await openCase(item.dispute_id || item.id);
    }));
    line.append(link);
    casesUl.append(line);
  }
  detail.append(casesUl.childElementCount ? casesUl : node('p', 'Belum ada kasus moderasi.', 'muted'));

  const auditList = data.audit || [];
  detail.append(node('h4', 'Riwayat audit nomor'));
  if (auditList.length) {
    const aUl = node('ul');
    for (const a of auditList) {
      const li = node('li');
      li.append(node('strong', caseAuditActions[a.action] || a.action), node('small', [a.actor, date(a.created_at)].filter(Boolean).join(' · ')));
      if (a.reason) li.append(node('p', a.reason));
      aUl.append(li);
    }
    detail.append(aUl);
  } else {
    detail.append(node('p', 'Belum ada catatan audit.', 'muted'));
  }

  detail.hidden = false;
  title.focus();
}
$('#number-form').addEventListener('submit', event => {
  event.preventDefault();
  const form = event.currentTarget;
  action(form.querySelector('button'), () => loadNumbers(0, new URLSearchParams(new FormData(form)).toString()));
});
$('#number-prev').addEventListener('click', () => action(null, () => loadNumbers(Math.max(0, state.numberOffset - 50))));
$('#number-next').addEventListener('click', () => action(null, () => loadNumbers(state.numberOffset + 50)));
const curationFields = {
  'verified-numbers': [
    ['phone_e164', 'Nomor telepon', 'tel', true],
    ['display_label', 'Nama yang ditampilkan', 'text', true],
    ['kind', 'Kategori', ['BUSINESS', 'OFFICIAL', 'PUBLIC_SERVICE', 'CAMPUS']],
    ['status', 'Status', ['ACTIVE', 'INACTIVE', 'REVOKED']],
    ['expires_at', 'Berlaku sampai', 'datetime-local', true]
  ],
  emergency: [
    ['code', 'Kode entri', 'text', true],
    ['name', 'Nama layanan', 'text', true],
    ['scope', 'Cakupan', ['LOCAL', 'NATIONAL']],
    ['agency_type', 'Jenis instansi', ['DAMKAR', 'TERPADU', 'POLISI', 'AMBULANS_RS', 'SAR', 'PLN', 'JASA_MARGA']],
    ['province', 'Provinsi', 'text'],
    ['city_regency', 'Kabupaten / kota', 'text'],
    ['contacts.short_code', 'Nomor pendek', 'tel'],
    ['contacts.phone_numbers', 'Nomor telepon (satu per baris)', 'list'],
    ['contacts.whatsapp_number', 'Nomor WhatsApp', 'tel'],
    ['contacts.whatsapp_template', 'Pesan WhatsApp', 'textarea'],
    ['capabilities', 'Layanan (satu per baris)', 'list'],
    ['address', 'Alamat', 'text'],
    ['location', 'Koordinat posko (bujur, lintang)', 'coordinates'],
    ['is_24_hours', 'Tersedia 24 jam', 'checkbox']
  ],
  'official-channels': [
    ['channel_slug', 'Kode kanal', 'text', true],
    ['title', 'Nama kanal', 'text', true],
    ['authority_name', 'Instansi', 'text', true],
    ['description', 'Deskripsi', 'textarea'],
    ['action_links.website_url', 'Situs resmi (HTTPS)', 'url', true],
    ['action_links.phone_dial', 'Nomor telepon', 'tel'],
    ['action_links.whatsapp_url', 'Tautan WhatsApp (HTTPS)', 'url'],
    ['action_links.email', 'Email layanan', 'email'],
    ['related_categories', 'Kode kategori (satu per baris)', 'list'],
    ['required_evidence_checklist', 'Bukti yang dibutuhkan (satu per baris)', 'list'],
    ['step_by_step_guide', 'Langkah pelaporan (satu per baris)', 'list'],
    ['display_order', 'Urutan tampil', 'number'],
    ['is_active', 'Kanal aktif', 'checkbox']
  ]
};
const sourceFields = [
  ['source_url', 'Tautan sumber verifikasi (HTTPS)', 'url', true],
  ['verified_at', 'Terakhir diverifikasi', 'datetime-local', true]
];
const fieldLabels = {
  BUSINESS: 'Bisnis', OFFICIAL: 'Instansi resmi', PUBLIC_SERVICE: 'Layanan publik', CAMPUS: 'Layanan kampus',
  ACTIVE: 'Aktif', INACTIVE: 'Nonaktif', REVOKED: 'Dicabut',
  LOCAL: 'Daerah', NATIONAL: 'Nasional', AMBULANS_RS: 'Ambulans / rumah sakit', JASA_MARGA: 'Jasa Marga'
};
function fieldValue(record, path) {
  return path.split('.').reduce((value, key) => value?.[key], record);
}
function localDateTime(value) {
  if (!value) return '';
  const time = new Date(value);
  if (Number.isNaN(time.valueOf()) || time.getFullYear() < 1900) return '';
  return new Date(time.getTime() - time.getTimezoneOffset() * 60000).toISOString().slice(0, 16);
}
function curationField(field, values, immutable) {
  const [path, title, type, required] = field;
  const value = fieldValue(values, path);
  const label = node('label', title);
  let input;
  if (Array.isArray(type)) {
    input = node('select');
    const options = value && !type.includes(value) ? [...type, value] : type;
    for (const option of options) {
      const item = node('option', fieldLabels[option] || option);
      item.value = option;
      input.append(item);
    }
    input.value = value ?? type[0];
  } else if (type === 'list' || type === 'textarea') {
    input = node('textarea');
    input.rows = 3;
    input.value = type === 'list' ? (value || []).join('\n') : (value ?? '');
  } else {
    input = node('input');
    input.type = type === 'coordinates' ? 'text' : type;
    if (type === 'checkbox') {
      label.className = 'check';
      input.checked = value ?? true;
    } else if (type === 'coordinates') {
      input.value = value?.coordinates?.join(', ') || '';
      input.placeholder = '106.8272, -6.1754';
      label.append(node('small', 'Isi agar posko dapat diurutkan berdasarkan jarak di HP.'));
    } else if (type === 'datetime-local') {
      input.value = localDateTime(value);
      input.defaultValue = input.value;
    } else {
      input.value = value ?? (type === 'number' ? '0' : '');
    }
  }
  input.name = path;
  input.readOnly = immutable;
  input.required = Boolean(required) && !immutable;
  label.append(input);
  return label;
}
function recordId(record, kind) {
  return fieldValue(record, curationFields[kind][0][0]);
}
function recordTitle(record, kind) {
  return record.display_label || record.name || record.title || recordId(record, kind);
}
function closeEditor() {
  state.editingRecord = null;
  if ($('#emergency-preview').open) $('#emergency-preview').close();
  $('#curation-form').hidden = true;
  $('#curation-fields').replaceChildren();
  $('#curation-form').elements.reason.value = '';
}
function openEditor(record = null) {
  const kind = state.curationKind;
  if (!kind) return;
  const now = new Date();
  const values = record || { verified_at: now.toISOString(), expires_at: new Date(now.getTime() + 180 * 86400000).toISOString() };
  const form = $('#curation-form');
  state.editingRecord = record;
  $('#curation-title').textContent = record ? recordTitle(record, kind) : 'Entri baru';
  $('#curation-fields').replaceChildren(...[...curationFields[kind], ...sourceFields].map((field, index) =>
    curationField(field, values, Boolean(record) && index === 0)
  ));
  form.elements.reason.value = '';
  $('#save-record').textContent = kind === 'emergency' ? 'Pratinjau publikasi' : 'Simpan entri';
  if (kind === 'emergency') {
    const scope = form.elements.scope;
    const updateRequired = () => {
      const local = scope.value === 'LOCAL';
      form.elements.province.required = local;
      form.elements.city_regency.required = local;
    };
    scope.addEventListener('change', updateRequired);
    updateRequired();
  }
  const remove = $('#delete-record');
  remove.hidden = !record;
  remove.textContent = kind === 'emergency' ? 'Hapus entri' : 'Cabut entri';
  form.hidden = false;
  form.elements[curationFields[kind][record ? 1 : 0][0]].focus();
}
function renderCurationList() {
  const kind = state.curationKind;
  const query = $('#curation-search').value.trim().toLowerCase();
  const list = $('#curation-list');
  const matches = state.records.filter(record =>
    [recordTitle(record, kind), recordId(record, kind), record.province, record.city_regency, record.address,
      record.agency_type, record.authority_name, record.contacts?.short_code, record.contacts?.whatsapp_number,
      ...(record.contacts?.phone_numbers || []), record.action_links?.phone_dial]
      .some(value => typeof value === 'string' && value.toLowerCase().includes(query))
  );
  $('#curation-count').textContent = `${matches.length} dari ${state.records.length} entri`;
  list.replaceChildren(...matches.map(record => {
    const button = node('button');
    button.type = 'button';
    button.append(node('strong', recordTitle(record, kind)), node('small', recordId(record, kind)));
    button.addEventListener('click', () => openEditor(record));
    return button;
  }));
  if (!matches.length) {
    list.append(node('p', query ? 'Tidak ada entri yang cocok.' : 'Dataset belum memiliki entri.', 'muted'));
  }
}
async function loadCuration() {
  const kind = $('#curation-kind').value;
  const request = ++state.curationRequest;
  state.curationKind = '';
  state.records = [];
  closeEditor();
  $('#new-record').disabled = true;
  $('#curation-search').value = '';
  $('#curation-list').replaceChildren();
  const records = items(await api('/' + kind));
  if (request !== state.curationRequest || state.role !== 'ADMIN') return;
  state.curationKind = kind;
  state.records = records;
  $('#new-record').disabled = false;
  $('#new-record').textContent = kind === 'emergency' ? 'Tambah posko atau nomor' : 'Entri baru';
  renderCurationList();
}
function curationValue(input, type, original) {
  if (type === 'list') return input.value.split('\n').map(line => line.trim()).filter(Boolean);
  if (type === 'checkbox') return input.checked;
  if (type === 'number') return input.valueAsNumber || 0;
  if (type === 'coordinates') {
    if (!input.value.trim()) return null;
    const parts = input.value.split(',').map(part => part.trim());
    const coordinates = parts.map(Number);
    if (parts.length !== 2 || parts.some(part => !part) || !coordinates.every(Number.isFinite)
      || Math.abs(coordinates[0]) > 180 || Math.abs(coordinates[1]) > 90) {
      throw new Error('Isi koordinat dalam format bujur, lintang.');
    }
    return { type: 'Point', coordinates };
  }
  if (type === 'datetime-local') {
    return original && input.value === input.defaultValue ? original : new Date(input.value).toISOString();
  }
  return input.value.trim();
}
$('#curation-kind').addEventListener('change', () => action(null, loadCuration));
$('#curation-search').addEventListener('input', () => { if (state.curationKind) renderCurationList(); });
$('#new-record').addEventListener('click', () => openEditor());
$('#cancel-record').addEventListener('click', () => {
  closeEditor();
  $('#new-record').focus();
});
const emergencyPreview = $('#emergency-preview');
let emergencyDraft;
async function saveCuration(kind, id, body) {
  const path = '/' + kind + (id ? '/' + encodeURIComponent(id) : '');
  await api(path, { method: id ? 'PUT' : 'POST', body: JSON.stringify(body) });
}
function showEmergencyPreview(id, body) {
  const phones = [body.contacts.short_code, ...body.contacts.phone_numbers].filter(Boolean);
  const whatsapp = body.contacts.whatsapp_number;
  if (!phones.length && !whatsapp) throw new Error('Isi setidaknya satu nomor telepon, nomor pendek, atau WhatsApp.');
  const validNumber = /^(?:\+[1-9][0-9]{6,14}|[1-9][0-9]{2,5}|150[0-9]{4})$/;
  if ([...phones, whatsapp].filter(Boolean).some(number => !validNumber.test(number))) {
    throw new Error('Gunakan format +62 untuk nomor Indonesia lengkap, atau masukkan nomor pendek resmi.');
  }
  const source = new URL(body.source_url);
  if (source.protocol !== 'https:' || source.username || source.password) {
    throw new Error('Gunakan tautan HTTPS dari sumber resmi.');
  }
  const fields = $('#emergency-preview-fields');
  fields.replaceChildren();
  for (const [label, value] of [
    ['Nama layanan', body.name],
    ['Cakupan', body.scope === 'NATIONAL' ? 'Nasional' : [body.city_regency, body.province].join(', ')],
    ['Telepon', [...new Set(phones)].join(', ')],
    ['WhatsApp', whatsapp],
    ['Alamat', body.address],
    ['Jam layanan', body.is_24_hours ? 'Siaga 24 jam' : 'Sesuai jam kerja'],
    ['Urutan jarak', body.location ? body.location.coordinates.join(', ') : 'Koordinat belum diisi'],
    ['Sumber resmi', body.source_url],
    ['Diverifikasi', date(body.verified_at)]
  ]) {
    if (value) fields.append(node('dt', label), node('dd', value));
  }
  emergencyDraft = { id, body };
  $('#emergency-preview-error').hidden = true;
  emergencyPreview.showModal();
  $('#edit-emergency').focus();
}
emergencyPreview.addEventListener('close', () => { emergencyDraft = undefined; });
emergencyPreview.addEventListener('cancel', event => {
  if ($('#publish-emergency').disabled) event.preventDefault();
});
$('#edit-emergency').addEventListener('click', () => emergencyPreview.close());
$('#publish-emergency').addEventListener('click', async event => {
  if (!emergencyDraft || !emergencyPreview.open) return;
  const { id, body } = emergencyDraft;
  const publish = event.currentTarget;
  const edit = $('#edit-emergency');
  const error = $('#emergency-preview-error');
  error.hidden = true;
  publish.disabled = edit.disabled = true;
  try {
    await saveCuration('emergency', id, body);
  } catch (failure) {
    error.textContent = failure.message || 'Publikasi gagal.';
    error.hidden = false;
    return;
  } finally {
    publish.disabled = edit.disabled = false;
  }
  emergencyPreview.close();
  if (state.role === 'ADMIN') {
    await action(null, async () => {
      await loadCuration();
      status('Kontak darurat diterbitkan dan perubahan tercatat.');
    });
  }
});
$('#curation-form').addEventListener('submit', event => {
  event.preventDefault();
  const form = event.currentTarget;
  action($('#save-record'), async () => {
    const kind = state.curationKind;
    const record = state.editingRecord;
    const body = { reason: form.elements.reason.value.trim() };
    if (!body.reason) throw new Error('Isi alasan perubahan.');
    for (const [path, , type] of [...curationFields[kind], ...sourceFields]) {
      const [parent, child] = path.split('.');
      const original = fieldValue(record, path);
      const value = curationValue(form.elements[path], type, original);
      if (child) {
        body[parent] ??= { ...record?.[parent] };
        body[parent][child] = value;
      } else {
        body[parent] = value;
      }
    }
    const id = record && recordId(record, kind);
    if (kind === 'emergency') {
      showEmergencyPreview(id, body);
      return;
    }
    await saveCuration(kind, id, body);
    if (state.curationKind === kind) await loadCuration();
    status('Entri disimpan dengan jejak audit.');
  });
});
$('#delete-record').addEventListener('click', event => action(event.currentTarget, async () => {
  const reason = $('#curation-form').elements.reason.value.trim();
  if (!reason) throw new Error('Isi alasan perubahan.');
  const kind = state.curationKind;
  const id = recordId(state.editingRecord, kind);
  if (!confirm(kind === 'emergency' ? 'Hapus entri darurat ini?' : 'Cabut entri ini?')) return;
  await api('/' + kind + '/' + encodeURIComponent(id), { method: 'DELETE', body: JSON.stringify({ reason }) });
  if (state.curationKind === kind) await loadCuration();
  status('Perubahan tersimpan.');
}));
$('#import-form').addEventListener('submit', event => { event.preventDefault(); const form = event.currentTarget; action(form.querySelector('button'), async () => { const data = new FormData(form); const dryRun = form.elements.dry_run.checked; const kind = data.get('kind'); data.delete('kind'); data.delete('dry_run'); const result = await api('/import?kind=' + encodeURIComponent(kind) + '&dry_run=' + dryRun, { method: 'POST', body: data }); $('#import-result').textContent = JSON.stringify(result, null, 2); status(dryRun ? 'Validasi selesai. Belum ada data disimpan.' : 'Impor selesai.'); }); });
const caseAuditActions = {
  ACCEPT: 'Diterima',
  REJECT: 'Ditolak',
  NEEDS_INFO: 'Pemeriksaan lanjutan',
  CONFIRM_DANGER: 'Bahaya penipuan dikonfirmasi',
  PHONE_OVERRIDE: 'Override reputasi nomor',
  DATASET_EXPORT: 'Ekspor dataset',
  DATASET_IMPORT: 'Impor dataset',
  CURATION_POST: 'Tambah direktori publik',
  CURATION_PUT: 'Ubah direktori publik',
  CURATION_PATCH: 'Perbarui direktori publik',
  CURATION_DELETE: 'Cabut / hapus direktori publik',
  STAFF_CREATE: 'Tambah akun staf',
  STAFF_UPDATE: 'Ubah akses staf',
  STAFF_RESET_TOTP: 'Reset TOTP staf',
  STAFF_PASSWORD_CHANGE: 'Ganti kata sandi staf',
  STAFF_LOGIN: 'Masuk panel staf',
  STAFF_LOGOUT: 'Keluar panel staf',
  FEEDBACK_UPDATE: 'Tindak lanjut feedback pengguna',
  FEEDBACK_REPORT_EXPORT: 'Unduh laporan Markdown feedback'
};
const verificationSources = { REPORT_EVIDENCE: 'Bukti dari laporan', INDEPENDENT_SOURCE: 'Sumber independen', STAFF_VERIFICATION: 'Pemeriksaan langsung oleh staf' };
function appendVerificationDetails(target, entry) {
  if (entry.verification_source) target.append(node('small', `Sumber verifikasi · ${verificationSources[entry.verification_source] || entry.verification_source}`));
  if (entry.verification_notes) target.append(node('p', entry.verification_notes, 'verification-notes'));
}
let audit = { request: 0, page: 0, cursors: [''], filters: '' };
function resetAudit() {
  audit = { request: audit.request + 1, page: 0, cursors: [''], filters: '' };
  $('#audit-form').reset();
  $('#audit-rows').replaceChildren();
  $('#audit-page').textContent = '';
  $('#audit-prev').hidden = true;
  $('#audit-next').hidden = true;
}
function auditFilters(form) {
  const params = new URLSearchParams();
  const { target, actor, from, to } = Object.fromEntries(new FormData(form));
  if (target.trim()) params.set('target', target.trim());
  if (actor.trim()) params.set('actor', actor.trim());
  if (from && to && from > to) throw new Error('Tanggal awal harus sebelum atau sama dengan tanggal akhir.');
  if (from) params.set('from', new Date(from + 'T00:00:00').toISOString());
  if (to) {
    const end = new Date(to + 'T00:00:00');
    end.setDate(end.getDate() + 1);
    const lastMillisecond = new Date(end.getTime() - 1).toISOString();
    params.set('to', lastMillisecond.replace('Z', '999999Z'));
  }
  return params.toString();
}
async function loadAudit(page = audit.page, filters = audit.filters) {
  const request = ++audit.request;
  const params = new URLSearchParams(filters);
  params.set('limit', 100);
  if (page) params.set('cursor', audit.cursors[page]);
  const { data, headers } = await api('/audit?' + params, { includeHeaders: true });
  if (request !== audit.request || state.role !== 'ADMIN') return;
  const next = headers.get('X-Next-Cursor');
  const cursors = audit.cursors.slice(0, page + 1);
  if (next) cursors.push(next);
  audit = { request, page, cursors, filters };
  const rows = items(data).map(item => {
    const row = node('tr');
    const target = node('td');
    target.append(node('div', caseAuditActions[item.action] || item.action), node('small', item.target));
    const reason = node('td', item.reason);
    appendVerificationDetails(reason, item);
    row.append(node('td', date(item.created_at)), node('td', item.actor), target, reason);
    return row;
  });
  if (!rows.length) {
    const row = node('tr');
    const cell = node('td', 'Tidak ada perubahan untuk filter ini.');
    cell.colSpan = 4;
    row.append(cell);
    rows.push(row);
  }
  $('#audit-rows').replaceChildren(...rows);
  $('#audit-page').textContent = `Halaman ${page + 1}`;
  $('#audit-prev').hidden = page === 0;
  $('#audit-next').hidden = !next;
}
$('#audit-form').addEventListener('submit', event => {
  event.preventDefault();
  const form = event.currentTarget;
  action(form.querySelector('button'), () => loadAudit(0, auditFilters(form)));
});
$('#audit-prev').addEventListener('click', event => action(event.currentTarget, () => loadAudit(audit.page - 1)));
$('#audit-next').addEventListener('click', event => action(event.currentTarget, () => loadAudit(audit.page + 1)));
$('#export-form').addEventListener('submit', event => { event.preventDefault(); const form = event.currentTarget; action(form.querySelector('button'), async () => { const query = new URLSearchParams(new FormData(form)); const response = await fetch('/api/v1/admin/export?' + query, { credentials: 'same-origin', cache: 'no-store' }); if (!response.ok) { if (response.status === 403) await restoreSession(false); const body = await response.json().catch(() => ({})); throw new Error(body.message || 'Ekspor gagal.'); } const blob = await response.blob(); const url = URL.createObjectURL(blob); const link = node('a'); link.href = url; link.download = `calltag-${query.get('dataset')}.${query.get('format')}`; document.body.append(link); link.click(); link.remove(); setTimeout(() => URL.revokeObjectURL(url), 1000); status('Rekap siap diunduh.'); }); });

function showOneTimeTOTP(provision) {
  $('#totp-username').textContent = '@' + (provision.username || '');
  $('#totp-secret').textContent = provision.totp_secret || '';
  $('#totp-uri').textContent = provision.otpauth_uri || '';
  $('#staff-totp-output').hidden = false;
}
$('#copy-totp-secret').addEventListener('click', async () => {
  const secret = $('#totp-secret').textContent;
  if (!secret) return;
  try { await navigator.clipboard.writeText(secret); status('Kode Base32 TOTP disalin.'); } catch { status('Gagal menyalin otomatis; salin secara manual.', true); }
});
$('#close-totp-output').addEventListener('click', () => {
  $('#totp-secret').textContent = '';
  $('#totp-uri').textContent = '';
  $('#staff-totp-output').hidden = true;
});
async function loadStaff() {
  if (state.role !== 'ADMIN') return;
  const request = ++state.staffRequests;
  const list = await api('/staff');
  if (request !== state.staffRequests || state.role !== 'ADMIN') return;
  const rows = items(list).map(member => {
    const row = node('tr');
    const acts = node('td');
    const wrap = node('div', undefined, 'table-actions');
    const nextRole = member.role === 'ADMIN' ? 'MOD' : 'ADMIN';
    const roleBtn = node('button', `Ubah ke ${nextRole}`, 'quiet');
    roleBtn.type = 'button';
    roleBtn.addEventListener('click', () => {
      const reason = prompt(`Alasan mengubah peran @${member.username} menjadi ${nextRole}:`);
      if (!reason || !reason.trim()) return;
      action(roleBtn, async () => {
        await api('/staff/' + encodeURIComponent(member.id), { method: 'PATCH', body: JSON.stringify({ role: nextRole, reason: reason.trim() }) });
        await loadStaff();
        status(`Peran @${member.username} diperbarui menjadi ${nextRole}.`);
      });
    });
    const toggleBtn = node('button', member.active ? 'Nonaktifkan' : 'Aktifkan', member.active ? 'danger' : 'quiet');
    toggleBtn.type = 'button';
    if (member.id === state.id && member.active) toggleBtn.disabled = true;
    toggleBtn.addEventListener('click', () => {
      const nextActive = !member.active;
      const reason = prompt(`Alasan ${nextActive ? 'mengaktifkan' : 'menonaktifkan'} @${member.username}:`);
      if (!reason || !reason.trim()) return;
      action(toggleBtn, async () => {
        await api('/staff/' + encodeURIComponent(member.id), { method: 'PATCH', body: JSON.stringify({ active: nextActive, reason: reason.trim() }) });
        await loadStaff();
        status(`Status @${member.username} diperbarui.`);
      });
    });
    const totpBtn = node('button', 'Reset TOTP', 'quiet');
    totpBtn.type = 'button';
    totpBtn.addEventListener('click', () => {
      const reason = prompt(`Alasan reset autentikator TOTP @${member.username}:`);
      if (!reason || !reason.trim()) return;
      action(totpBtn, async () => {
        const res = await api('/staff/' + encodeURIComponent(member.id) + '/reset-totp', { method: 'POST', body: JSON.stringify({ reason: reason.trim() }) });
        showOneTimeTOTP(res);
        status(`TOTP @${member.username} direset dan sesi lama dicabut.`);
      });
    });
    wrap.append(roleBtn, toggleBtn, totpBtn);
    acts.append(wrap);
    const roleCell = node('td');
    roleCell.append(node('span', member.role, `ct-badge ${member.role === 'ADMIN' ? 'tier-clean' : 'tier-neutral'}`));
    const activeCell = node('td');
    activeCell.append(node('span', member.active ? 'Aktif' : 'Nonaktif', `ct-badge ${member.active ? 'tier-clean' : 'tier-danger'}`));
    row.append(
      node('td', '@' + member.username + (member.id === state.id ? ' (Anda)' : '')),
      roleCell,
      activeCell,
      acts
    );
    return row;
  });
  if (!rows.length) {
    const row = node('tr');
    const cell = node('td', 'Belum ada akun staf.');
    cell.colSpan = 4;
    row.append(cell);
    rows.push(row);
  }
  $('#staff-rows').replaceChildren(...rows);
}
$('#create-staff-form').addEventListener('submit', event => {
  event.preventDefault();
  const form = event.currentTarget;
  action(form.querySelector('button[type="submit"]'), async () => {
    const body = Object.fromEntries(new FormData(form));
    const created = await api('/staff', { method: 'POST', body: JSON.stringify(body) });
    form.reset();
    showOneTimeTOTP(created);
    await loadStaff();
    status(`Akun staf @${created.username} berhasil dibuat.`);
  });
});
$('#password-form').addEventListener('submit', event => {
  event.preventDefault();
  const form = event.currentTarget;
  action(form.querySelector('button[type="submit"]'), async () => {
    const body = Object.fromEntries(new FormData(form));
    await api('/auth/password', { method: 'POST', body: JSON.stringify(body) });
    form.reset();
    status('Kata sandi Anda berhasil diperbarui.');
  });
});

const feedbackCategoryLabels = {
  EVALUATION: 'Evaluasi Umum',
  FEATURE_REQUEST: 'Permintaan Fitur',
  UI_UX: 'Masukan UI/UX',
  BUG_REPORT: 'Laporan Bug'
};
const feedbackStatusLabels = {
  NEW: 'Baru',
  REVIEWED: 'Sudah Ditinjau',
  FOLLOWED_UP: 'Ditindaklanjuti'
};
const feedbackFeatureLabels = {
  CONTACT_TAGS: 'Tag Kontak Komunitas',
  ANTI_UNSAVED_CALL: 'Anti Nomor Asing',
  FOCUS_MODE: 'Mode Fokus',
  PASTE_CHECK: 'Cek Clipboard',
  EMERGENCY_CAMPUS: 'Darurat & Nomor Resmi',
  CALLER_ID: 'Overlay Caller ID'
};

function feedbackFilterParams() {
  const params = new URLSearchParams();
  const raw = Object.fromEntries(new FormData($('#feedback-filter-form')));
  if ((raw.category || '').trim()) params.set('category', raw.category.trim());
  if ((raw.status || '').trim()) params.set('status', raw.status.trim());
  if ((raw.rating || '').trim()) params.set('rating', raw.rating.trim());
  if ((raw.q || '').trim()) params.set('q', raw.q.trim());
  return params;
}

function renderFeedbackSummary(summary) {
  const s = summary || {};
  const metrics = [
    [String(s.total_count ?? 0), 'Total Masukan'],
    [s.total_count ? `${Number(s.average_rating || 0).toFixed(2)} ★` : '—', 'Rata-rata Kepuasan'],
    [s.total_count ? `${Number(s.avg_ease_of_use || 0).toFixed(2)} / ${Number(s.avg_tag_usefulness || 0).toFixed(2)}` : '—', 'Skor Mudah / Tag Kontak'],
    [`${s.new_count ?? 0} / ${s.followed_up_count ?? 0}`, 'Baru / Ditindaklanjuti']
  ].map(([value, label]) => {
    const box = node('div', undefined, 'metric');
    box.append(node('strong', value), node('span', label));
    return box;
  });
  $('#feedback-metrics').replaceChildren(...metrics);

  const distBox = node('div', undefined, 'feedback-box');
  distBox.append(node('h3', 'Distribusi Rating & Kategori'));
  const distList = node('div', undefined, 'feedback-pills');
  for (let star = 5; star >= 1; star--) {
    const cnt = s.rating_distribution?.[String(star)] ?? 0;
    distList.append(node('span', `${star}★: ${cnt}`, 'feedback-pill'));
  }
  const catList = node('div', undefined, 'feedback-pills');
  for (const [code, label] of Object.entries(feedbackCategoryLabels)) {
    const cnt = s.category_counts?.[code] ?? 0;
    catList.append(node('span', `${label}: ${cnt}`, 'feedback-pill'));
  }
  distBox.append(distList, catList);

  const featBox = node('div', undefined, 'feedback-box');
  featBox.append(node('h3', 'Fitur Favorit & Skor Pelindung Panggilan'));
  featBox.append(node('p', `Rata-rata Skor Pelindung Panggilan (Guard): ${s.total_count ? Number(s.avg_guard_usefulness || 0).toFixed(2) + ' / 5.00' : '—'}`, 'muted'));
  const featList = node('div', undefined, 'feedback-pills');
  const topFeatures = Array.isArray(s.top_features) ? s.top_features : [];
  if (!topFeatures.length) {
    featList.append(node('span', 'Belum ada fitur favorit dipilih', 'muted'));
  } else {
    for (const f of topFeatures) {
      featList.append(node('span', `${feedbackFeatureLabels[f.feature] || f.feature} (${f.count})`, 'feedback-pill'));
    }
  }
  featBox.append(featList);
  $('#feedback-breakdown').replaceChildren(distBox, featBox);
}

async function loadFeedback(offset = state.feedbackOffset) {
  const request = ++state.feedbackRequests;
  state.feedbackOffset = Math.max(0, offset);
  const params = feedbackFilterParams();
  params.set('limit', String(state.feedbackPageSize));
  params.set('offset', String(state.feedbackOffset));

  const res = await api('/feedback?' + params);
  if (request !== state.feedbackRequests) return;

  renderFeedbackSummary(res.summary);
  const rows = Array.isArray(res.items) ? res.items : [];
  const total = Number(res.total || 0);
  $('#feedback-count').textContent = total
    ? `Menampilkan ${state.feedbackOffset + 1}–${Math.min(state.feedbackOffset + rows.length, total)} dari ${total} masukan.`
    : 'Belum ada masukan pengguna yang cocok dengan filter ini.';

  const tableRows = rows.map(item => {
    const tr = node('tr');
    const colId = node('td');
    colId.append(node('div', item.feedback_id), node('small', date(item.created_at), 'muted'));

    const colAuthor = node('td');
    colAuthor.append(node('div', item.author_label || 'Pengguna Tamu'));
    const env = [item.app_version ? `v${item.app_version}` : '', item.device_model || '', item.android_version ? `Android ${item.android_version}` : ''].filter(Boolean).join(' · ');
    if (env) colAuthor.append(node('small', env, 'muted'));

    const colScore = node('td');
    colScore.append(node('div', `${feedbackCategoryLabels[item.category] || item.category}`));
    colScore.append(node('strong', `${item.rating}/5 ★`));
    const subs = [];
    if (item.ease_of_use_score) subs.push(`Mudah ${item.ease_of_use_score}`);
    if (item.tag_usefulness_score) subs.push(`Tag ${item.tag_usefulness_score}`);
    if (item.guard_usefulness_score) subs.push(`Guard ${item.guard_usefulness_score}`);
    if (subs.length) colScore.append(node('small', subs.join(' · '), 'muted'));

    const colBody = node('td');
    if ((item.comment || '').trim()) {
      colBody.append(node('p', item.comment, 'feedback-quote'));
    } else {
      colBody.append(node('p', '(Tanpa komentar esai)', 'muted'));
    }
    if (Array.isArray(item.favorite_features) && item.favorite_features.length) {
      const pills = node('div', undefined, 'feedback-pills');
      for (const feat of item.favorite_features) {
        pills.append(node('span', feedbackFeatureLabels[feat] || feat, 'feedback-pill'));
      }
      colBody.append(pills);
    }

    const colStatus = node('td');
    const form = node('form', undefined, 'feedback-triage');
    const select = node('select');
    select.name = 'status';
    for (const [val, label] of Object.entries(feedbackStatusLabels)) {
      const opt = node('option', label);
      opt.value = val;
      if (item.status === val) opt.selected = true;
      select.append(opt);
    }
    const note = node('textarea');
    note.name = 'admin_note';
    note.rows = 2;
    note.placeholder = 'Catatan tindak lanjut (opsional)';
    note.value = item.admin_note || '';
    const saveBtn = node('button', 'Simpan status', 'quiet');
    saveBtn.type = 'submit';
    form.append(select, note, saveBtn);
    if (item.reviewed_by) {
      form.append(node('small', `Ditinjau @${item.reviewed_by} · ${date(item.reviewed_at)}`, 'muted'));
    }
    form.addEventListener('submit', event => {
      event.preventDefault();
      action(saveBtn, async () => {
        await api('/feedback/' + encodeURIComponent(item.feedback_id), {
          method: 'PATCH',
          body: JSON.stringify({ status: select.value, admin_note: note.value })
        });
        status(`Status feedback ${item.feedback_id} diperbarui.`);
        await loadFeedback(state.feedbackOffset);
      });
    });
    colStatus.append(form);

    tr.append(colId, colAuthor, colScore, colBody, colStatus);
    return tr;
  });

  if (!tableRows.length) {
    const emptyRow = node('tr');
    const cell = node('td', 'Belum ada feedback pengguna.');
    cell.colSpan = 5;
    emptyRow.append(cell);
    tableRows.push(emptyRow);
  }
  $('#feedback-rows').replaceChildren(...tableRows);

  const hasPages = total > state.feedbackPageSize;
  $('#feedback-pagination').hidden = !hasPages;
  $('#feedback-prev').disabled = state.feedbackOffset === 0;
  $('#feedback-next').disabled = state.feedbackOffset + rows.length >= total;
  $('#feedback-page').textContent = hasPages ? `Halaman ${Math.floor(state.feedbackOffset / state.feedbackPageSize) + 1}` : '';
}

async function downloadFeedbackFile(endpoint, filename) {
  const response = await fetch(endpoint, { credentials: 'same-origin', cache: 'no-store' });
  if (!response.ok) {
    if (response.status === 403) await restoreSession(false);
    const body = await response.json().catch(() => ({}));
    throw new Error(body.message || 'Gagal mengunduh file laporan feedback.');
  }
  const blob = await response.blob();
  const url = URL.createObjectURL(blob);
  const link = node('a');
  link.href = url;
  link.download = filename;
  document.body.append(link);
  link.click();
  link.remove();
  setTimeout(() => URL.revokeObjectURL(url), 1000);
}

$('#feedback-filter-form').addEventListener('submit', event => {
  event.preventDefault();
  action(event.currentTarget.querySelector('button[type="submit"]'), () => loadFeedback(0));
});
$('#feedback-prev').addEventListener('click', event => action(event.currentTarget, () => loadFeedback(Math.max(0, state.feedbackOffset - state.feedbackPageSize))));
$('#feedback-next').addEventListener('click', event => action(event.currentTarget, () => loadFeedback(state.feedbackOffset + state.feedbackPageSize)));
$('#feedback-download-md').addEventListener('click', event => action(event.currentTarget, async () => {
  const params = feedbackFilterParams();
  const qs = params.toString();
  await downloadFeedbackFile('/api/v1/admin/feedback/report' + (qs ? '?' + qs : ''), 'calltag-feedback-report.md');
  status('Laporan Markdown (.md) berhasil diunduh.');
}));
$('#feedback-download-csv').addEventListener('click', event => action(event.currentTarget, async () => {
  await downloadFeedbackFile('/api/v1/admin/export?dataset=user_feedback&format=csv', 'calltag-user_feedback.csv');
  status('File CSV feedback berhasil diunduh.');
}));
$('#feedback-download-json').addEventListener('click', event => action(event.currentTarget, async () => {
  await downloadFeedbackFile('/api/v1/admin/export?dataset=user_feedback&format=json', 'calltag-user_feedback.json');
  status('File JSON feedback berhasil diunduh.');
}));
restoreSession();

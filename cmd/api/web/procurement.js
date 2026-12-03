'use strict';

const get = id => document.getElementById(id);
const form = get('item-form');
const fields = get('item-fields');
const save = get('save-item');
const check = get('check-item');
const reference = get('check-reference');
const toggleSuggestions = get('toggle-suggestions');
const suggestions = get('item-suggestions');
const money = new Intl.NumberFormat('en-US', {style:'currency', currency:'USD'});
const loadCategories = async () => {
  try {
    const response = await fetch('/v1/observability', {signal:AbortSignal.timeout(3500)});
    if (!response.ok) return;
    const {catalog} = await response.json();
    if (catalog?.categories?.length) {
      get('item-categories').replaceChildren(...catalog.categories.map(value => new Option(value.replaceAll('_', ' '), value)));
    }
  } catch {
    // The category field stays usable with the default suggestions.
  }
};
let draftRevision = 0;
let checked = null;
let checking = null;
let timer;
let saving = false;
let referenceRequest = null;

function node(tag, value, className) {
  const el = document.createElement(tag);
  el.textContent = value;
  if (className) el.className = className;
  return el;
}

function status(title, message, tone) {
  get('item-state').dataset.tone = tone;
  get('item-verdict').textContent = title;
  get('item-detail').textContent = message;
}

function prepareDraft() {
  return Object.fromEntries(new FormData(form).entries());
}

function updateSave() {
  save.disabled = saving || checked?.status === 'duplicate' || !form.checkValidity();
  save.textContent = saving ? 'Menyimpan…' : 'Simpan barang';
}

toggleSuggestions.onclick = () => {
  suggestions.hidden = !suggestions.hidden;
  toggleSuggestions.textContent = suggestions.hidden ? 'Tampilkan saran' : 'Abaikan saran';
  toggleSuggestions.setAttribute('aria-expanded', String(!suggestions.hidden));
};

function resetReview() {
  checked = null;
  suggestions.hidden = false;
  toggleSuggestions.hidden = true;
  toggleSuggestions.textContent = 'Abaikan saran';
  toggleSuggestions.setAttribute('aria-expanded', 'true');
  get('item-matches').replaceChildren();
  get('master-match-title').hidden = true;
  get('confidence-help').hidden = true;
  updateSave();
}

const audienceLabels = {adult:'dewasa', men:'pria dewasa', women:'wanita dewasa', child:'anak'};
const scoreLabels = {title:'Judul', description:'Deskripsi', category:'Kategori'};
let initialWeights = {title:45, description:50, category:5};
const scoreFormatter = new Intl.NumberFormat('id-ID', {maximumFractionDigits:1});
const scoreThreshold = get('catalog-score-threshold');
const scoreSliders = Object.fromEntries(Object.entries(scoreLabels).map(([key,label]) => {
  const input = Object.assign(document.createElement('input'), {
    type:'range', id:'catalog-weight-' + key, min:0, max:100, value:initialWeights[key]
  });
  const output = node('output', input.value);
  output.setAttribute('for', input.id);
  const wrapper = node('label', label, 'field-label');
  wrapper.htmlFor = input.id;
  wrapper.append(output,input);
  get('catalog-score-weights').append(wrapper);
  return [key, {input, output, wrapper}];
}));
let catalogResult = null;

function catalogScore(item, weights) {
  const features = item.signals || {};
  const active = Object.keys(scoreLabels).filter(key => Object.hasOwn(features,key));
  const totalWeight = active.reduce((sum,key) => sum + weights[key], 0);
  if (!totalWeight) return {score:null, parts:[]};
  const parts = active.map(key => ({
    key, value:features[key], points:100 * weights[key] * features[key] / totalWeight
  }));
  const weighted = active.reduce((sum,key) => sum + weights[key] * features[key], 0);
  const score = Math.round(1000 * weighted / totalWeight) / 10;
  return {score, parts};
}

const matchTier = {same_sku:0, same_asin:1, asin:1, same_spec:2, similar_sku:3};

function rankedSuggestions(items, weights) {
  return items.map((item,index) => ({item,index,...catalogScore(item,weights)})).sort((a,b) =>
    (matchTier[a.item.kind || a.item.evidence] ?? 4) - (matchTier[b.item.kind || b.item.evidence] ?? 4) ||
    (b.item.hybrid_score ?? -1) - (a.item.hybrid_score ?? -1) ||
    (b.score ?? -1) - (a.score ?? -1) || a.index - b.index);
}

function scoreHeading(rank, score, priority) {
  const head = node('div', '', 'catalog-score-head');
  head.append(node('strong', 'Peringkat #' + rank, 'item-rank'),
    node('span', score == null ? 'Confidence —' : 'Confidence ' + scoreFormatter.format(score) + '/100' +
      (priority ? ' · Prioritas tinjau' : ''), 'catalog-score-value'));
  return head;
}

function refreshCatalogScores() {
  const weights = Object.fromEntries(Object.entries(scoreSliders).map(([key,slider]) => {
    const hasSignal = item => Object.hasOwn(item.signals || {}, key);
    const available = catalogResult?.matches.some(hasSignal) || checked?.matches.some(hasSignal);

    slider.wrapper.dataset.unused = String(Boolean(catalogResult?.matches.length) && !available);
    slider.output.textContent = slider.input.value;
    return [key, Number(slider.input.value)];
  }));
  get('catalog-threshold-value').textContent = scoreThreshold.value;
  const master = checked?.matches || [];
  get('master-match-title').hidden = !master.length;
  get('confidence-help').hidden = !(master.length || catalogResult?.matches.length);
  renderMasterMatches(rankedSuggestions(master,weights));
  if (!catalogResult) return;

  const list = get('catalog-check-matches');
  const expanded = new Set([...list.querySelectorAll('details[open][data-score-item]')].map(detail => detail.dataset.scoreItem));
  const rows = rankedSuggestions(catalogResult.matches,weights);
  list.replaceChildren(...rows.map((row,index) => renderCatalogMatch(row, index, expanded)));
}

function appendBreakdown(detail, parts) {
  const breakdown = node('dl', '', 'catalog-score-breakdown');
  for (const part of parts) {
    breakdown.append(node('dt', scoreLabels[part.key] + ' · cocok ' + scoreFormatter.format(part.value * 100) + '%'),
      node('dd', '+' + scoreFormatter.format(part.points) + ' poin'));
  }
  detail.append(breakdown);
}

function renderCatalogMatch({item,index,score,parts}, rank, expanded) {
  const proof = {
    asin: 'ASIN yang sama', title_size: 'Ukuran disebut di judul',
    description_size: 'Ukuran disebut di deskripsi', title_terms: 'Pencocokan judul', description_terms: 'Fitur deskripsi ditemukan'
  };
  const priority = score != null && score >= Number(scoreThreshold.value);
  const row = node('li', '', priority ? 'catalog-score-priority' : '');
  row.append(scoreHeading(rank+1,score,priority), node('span', proof[item.evidence], 'item-match-label'), node('strong', item.title, 'item-match-name'),
    node('p', ['ASIN ' + item.asin, item.category, item.price_usd == null ? '' : money.format(item.price_usd)].filter(Boolean).join(' · '), 'item-match-spec'));
  const evidence = item.description_match;
  if (evidence) {
    for (const [key, label] of [['in_description','Di deskripsi katalog'], ['in_title','Di judul katalog'], ['missing','Belum ditemukan']]) {
      if (evidence[key]?.length) {
        row.append(node('p', label + ': ' + evidence[key].join(', '), 'item-match-spec'));
      }
    }
  }
  if (item.audience) row.append(node('p', 'Target pemakai ' + audienceLabels[item.audience] + ' cocok menurut judul atau deskripsi katalog.', 'item-match-label'));
  if (score != null) {
    const detail = document.createElement('details');
    detail.dataset.scoreItem = item.asin;
    detail.open = expanded.has(item.asin);
    detail.append(node('summary', `Rincian skor · urutan katalog #${index+1} → #${rank+1}`));
    appendBreakdown(detail,parts);
    row.append(detail);
  }
  if (item.description) {
    const description = document.createElement('details');
    description.append(node('summary', 'Lihat deskripsi'), node('p', item.description));
    row.append(description);
  }
  const use = node('button', 'Pakai data katalog', 'text-button');
  use.type = 'button';
  use.onclick = () => {
    if (saving) return;
    const values = {asin:item.asin, title:item.title, category:item.category || '',
      description:item.description || '', price:item.price_usd == null ? '' : item.price_usd.toFixed(2)};
    for (const [key,value] of Object.entries(values)) form.elements.namedItem(key).value = value;
    draftChanged();
    form.elements.namedItem('sku').focus();
  };
  row.append(use);
  return row;
}

const calibrationStatus = get('calibration-status');
const calibrate = get('calibrate');
let calibrationRequest = null;
let weightsChanged = false;
function cancelCalibration() {
  calibrationRequest?.abort();
  calibrationRequest = null;
  calibrate.disabled = false;
}
function applyWeights(weights) {
  for (const key of Object.keys(scoreLabels)) scoreSliders[key].input.value = weights[key];
  refreshCatalogScores();
}
for (const slider of Object.values(scoreSliders)) slider.input.oninput = () => {
  weightsChanged = true;
  cancelCalibration();
  refreshCatalogScores();
  calibrationStatus.textContent = Object.values(scoreSliders).every(s => Number(s.input.value) === 0)
    ? 'Semua bobot nol. Naikkan minimal satu bobot untuk melihat skor.'
    : 'Bobot manual berlaku untuk pemeriksaan pada halaman ini.';
};
scoreThreshold.oninput = refreshCatalogScores;
get('reset-weights').onclick = () => {
  cancelCalibration();
  applyWeights(initialWeights);
  calibrationStatus.textContent = 'Bobot awal digunakan.';
};
calibrate.onclick = async () => {
  cancelCalibration();
  const controller = new AbortController();
  calibrationRequest = controller;
  calibrate.disabled = true;
  calibrationStatus.textContent = 'Menguji 231 kombinasi pada sampel master barang. Form tetap bisa digunakan…';
  try {
    const response = await fetch('/v1/items/calibrate', {method:'POST', signal:controller.signal});
    const data = await response.json();
    if (controller.signal.aborted) return;
    if (!response.ok) throw Error(data.message || 'Database belum tersedia.');
    const base = data.baseline_validation;
    const validation = data.validation;
    if (data.status === 'insufficient') {
      calibrationStatus.textContent = 'Sampel belum cukup untuk memilih bobot. Kasus dengan pesaing lain: '
        + data.training.competitive + ' pada data latih, ' + validation.competitive + ' pada data validasi. Bobot saat ini tetap dipakai.';
      return;
    }
    initialWeights = data.weights;
    weightsChanged = false;
    applyWeights(data.weights);
    const summary = data.status === 'calibrated' ? 'Bobot hasil kalibrasi diterapkan.' : 'Bobot awal dipakai. Kombinasi lain belum unggul pada pelatihan dan validasi.';
    calibrationStatus.textContent = summary + ' ASIN asal ditemukan pada ' + validation.retrieved + ' dari ' + validation.queries
      + ' pencarian validasi. MRR@12 (lebih tinggi lebih baik): ' + base.mrr_at_12.toFixed(3) + ' → ' + validation.mrr_at_12.toFixed(3)
      + '. Top-1 validasi: ' + (100 * validation.top1).toFixed(1) + '%.'
      + ' Keluarga produk dipisahkan antara latih dan validasi; SKU sumber disembunyikan.'
      + (data.persisted ? ' Bobot disimpan dan dipakai oleh API serta halaman berikutnya.' : '');
  } catch (error) {
    if (!controller.signal.aborted) calibrationStatus.textContent = 'Kalibrasi belum berhasil. ' + error.message + ' Bobot saat ini tetap dipakai.';
  } finally {
    if (calibrationRequest === controller) cancelCalibration();
  }
};

function renderCatalog(data) {
  catalogResult = null;
  const panel = get('catalog-check');
  panel.hidden = !data;
  refreshCatalogScores();
  const warning = get('catalog-asin-warning');
  warning.hidden = true;
  warning.replaceChildren();
  if (!data) return;
  const detail = get('catalog-check-detail');
  get('catalog-check-matches').replaceChildren();
  if (data.status !== 'ready') {
    detail.textContent = data.status === 'unpublished'
      ? 'Katalog impor belum dipublikasikan. Hasil saat ini berasal dari master barang.'
      : 'Pemeriksaan katalog impor tidak tersedia. Hasil master barang tetap ditampilkan.';
    return;
  }
  const count = new Intl.NumberFormat('id-ID').format(data.products);
  detail.textContent = data.matches.length
    ? 'Menampilkan ' + data.matches.length + ' kandidat dari katalog (' + count + ' produk).'
    : 'Tidak ditemukan kandidat untuk data yang diisi di katalog (' + count + ' produk).';
  if (data.audience) detail.textContent += ' Filter target pemakai: ' + audienceLabels[data.audience] + '.';
  if (data.unmatched_asin) {
    const product = data.unmatched_asin;
    warning.hidden = false;
    warning.append(node('strong', 'Periksa ASIN ' + product.asin),
      node('p', 'ASIN ini merujuk ke “' + product.title + '”. Kategori atau target ' + audienceLabels[data.audience] + ' tidak terkonfirmasi. Produk ini dipisahkan dari hasil.'));
    if (form.elements.namedItem('asin').value.trim()) {
      const clear = node('button', 'Kosongkan ASIN dan periksa lagi', 'text-button');
      clear.type = 'button';
      clear.onclick = () => {
        if (saving) return;
        form.elements.namedItem('asin').value = '';
        draftChanged();
      };
      warning.append(clear);
    }
  }
  catalogResult = data;
  refreshCatalogScores();
}

function renderMasterMatches(rows) {
  const list = get('item-matches');
  const expanded = new Set([...list.querySelectorAll('details[open]')].map(detail => detail.dataset.sku));
  const labels = {
    same_sku: 'SKU sudah digunakan',
    same_asin: 'ASIN sudah terdaftar',
    same_spec: 'Spesifikasi sama · SKU berbeda',
    similar_spec: 'Jenis dan ukuran sama',
    similar_title: 'Judul sama · tinjau deskripsi',
    similar_product: 'Barang serupa',
    similar_sku: 'SKU mirip · periksa kembali kode',
    spelling: 'Ejaan nama mirip · periksa kembali nama',
    hybrid: 'Hasil pencarian hybrid',
    semantic: 'Makna produk serupa'
  };
  list.replaceChildren(...rows.map(({item:match,score,parts},index) => {
    const row = document.createElement('li');
    row.append(
      scoreHeading(index+1,score,false), node('span', labels[match.kind], 'item-match-label'),
      node('strong', match.name, 'item-match-name'),
      node('p', [match.sku, match.asin && 'ASIN ' + match.asin, match.category, match.family, match.size_mm && match.size_mm + ' mm', match.material, match.specification].filter(Boolean).join(' · '), 'item-match-spec')
    );
    if (match.spelling_field && !['spelling','similar_sku'].includes(match.kind)) {
      row.append(node('p', match.spelling_field === 'sku' ? 'Periksa ejaan SKU.' : 'Periksa ejaan nama barang.', 'item-match-spec'));
    }
    if (match.hybrid_score != null) {
      row.append(node('p', 'Skor hybrid ' + match.hybrid_score.toFixed(5), 'item-match-spec'));
    }
    if (match.kind === 'semantic') {
      row.append(node('p', 'Kemiripan kosinus ' + match.cosine_similarity.toLocaleString('id-ID', {maximumFractionDigits:3}) + ' · semakin dekat ke 1, semakin mirip maknanya.', 'item-match-spec'));
    }
    if (match.kind === 'similar_spec') {
      const differences = [];
      if (match.material_diff) differences.push('Bahan berbeda');
      if (match.specification_diff) differences.push('Spesifikasi tambahan berbeda');
      if (differences.length) row.append(node('p', differences.join(' · '), 'item-difference'));
    }
    if (score != null) {
      const detail = document.createElement('details');
      detail.dataset.sku = match.sku;
      detail.open = expanded.has(match.sku);
      detail.append(node('summary', 'Rincian skor'));
      appendBreakdown(detail,parts);
      row.append(detail);
    }
    const copy = node('button', 'Salin SKU', 'text-button');
    copy.type = 'button';
    copy.onclick = async () => {
      try {
        await navigator.clipboard.writeText(match.sku);
        copy.textContent = 'SKU disalin';
      } catch {
        copy.textContent = 'SKU ' + match.sku;
      }
    };
    row.append(copy);
    return row;
  }));
}

function renderCheck(data) {
  resetReview();
  checked = data;
  renderCatalog(null);
  if (data.status === 'duplicate') {
    const existing = data.matches[0];
    status('SKU sudah digunakan', 'Isi SKU internal baru untuk menyimpan barang ini. SKU ' + existing.sku + ' sudah ada di master.', 'danger');
  } else if (data.status === 'review') {
    const count = data.total > data.matches.length
      ? ' Menampilkan ' + data.matches.length + ' dari ' + data.total + ' kecocokan.'
      : '';
    status('Ada barang serupa di master', 'Kamu bisa memakai informasi ini atau menyimpan draft dengan SKU baru.' + count, 'warn');
  } else if (data.reference?.unmatched_asin) {
    status('ASIN perlu diperiksa', 'Lihat produk yang terhubung ke ASIN ini sebelum menyimpan barang.', 'warn');
  } else if (data.reference?.matches.length) {
    status('Ada kandidat di katalog impor', 'Tinjau kandidat katalog di bawah sebelum menyimpan.', 'warn');
  } else if (data.reference && data.reference.status !== 'ready') {
    status('Katalog impor belum diperiksa', 'Periksa status katalog di bawah.', 'warn');
  } else {
    const sizeNote = data.size_mm ? ' Ukuran tercatat ' + data.size_mm + ' mm.' : '';
    status('Siap disimpan', 'Belum ditemukan SKU atau barang sejenis di master barang.' + sizeNote, 'success');
  }
  if (data.semantic_status === 'unavailable' || data.semantic_status === 'no_vectors') {
    get('item-detail').append(data.semantic_status === 'unavailable'
      ? ' Pemeriksaan makna belum tersedia.' : ' Master belum memiliki vektor siap pakai.');
  }
  toggleSuggestions.hidden = data.status === 'duplicate' || !(data.matches.length || data.reference?.matches.length || data.reference?.unmatched_asin);
  updateSave();
}

const savedDate = new Intl.DateTimeFormat('id-ID', {dateStyle:'medium',timeStyle:'short'});
const savedList = get('saved-list');
let savedRequest = null;
function vectorStatus(item) {
  if (item.embedding_status === 'ready') return 'Vektor siap · 384 dimensi';
  if (item.embedding_status === 'pending') return 'Vektor menunggu pemrosesan';
  return '';
}

function renderSavedItem(item) {
  const row = node('li', '');
  row.append(node('strong', item.title, 'item-match-name'),
    node('p', [item.sku, item.category, item.asin && 'ASIN ' + item.asin,
      item.price != null && money.format(Number(item.price))].filter(Boolean).join(' · '), 'item-match-spec'),
    node('p', '#' + item.id + ' · ' + savedDate.format(new Date(item.created_at)), 'item-match-spec'));
  if (vectorStatus(item)) {
    const state = node('p', vectorStatus(item), 'item-match-spec');
    if (item.embedding_version) state.title = item.embedding_version;
    row.append(state);
  }
  if (item.description) {
    const details = document.createElement('details');
    details.append(node('summary','Lihat deskripsi'),node('p',item.description));
    row.append(details);
  }
  return row;
}

async function loadSavedItems() {
  savedRequest?.abort();
  const controller = new AbortController();
  savedRequest = controller;
  const timeout = setTimeout(() => controller.abort(), 6000);
  get('saved-status').textContent = 'Memuat master barang…';
  try {
    const response = await fetch('/v1/items', {signal:controller.signal});
    if (!response.ok) throw Error('HTTP ' + response.status);
    const data = await response.json();
    if (savedRequest !== controller) return;
    savedList.replaceChildren(...data.items.map(renderSavedItem));
    get('saved-status').textContent = data.items.length
      ? 'Maksimal 10 barang terbaru, diurutkan berdasarkan ID penyimpanan.'
      : 'Master barang masih kosong.';
  } catch {
    if (savedRequest === controller) get('saved-status').textContent = 'Daftar belum berhasil dimuat. Klik Muat ulang untuk memeriksa master.';
  } finally {
    clearTimeout(timeout);
    if (savedRequest === controller) savedRequest = null;
  }
}

get('refresh-saved').onclick = loadSavedItems;

async function request(path, payload, signal) {
  const response = await fetch(path, {
    method: 'POST',
    headers: {'Content-Type':'application/json'},
    body: JSON.stringify(payload),
    signal
  });
  const data = await response.json();
  if (!response.ok && !(response.status === 409 && data.matches)) {
    throw Error(data.message || 'Permintaan gagal (HTTP ' + response.status + ').');
  }
  return data;
}

async function checkDraft() {
  clearTimeout(timer);
  checking?.abort();
  const controller = new AbortController();
  checking = controller;
  const revision = draftRevision;
  resetReview();
  renderCatalog(null);
  status('Memeriksa barang…', 'Memeriksa master barang dan katalog produk impor.', '');
  try {
    const data = await request('/v1/items/check', prepareDraft(), controller.signal);
    if (draftRevision === revision && checking === controller) renderCheck(data);
  } catch (error) {
    if (!controller.signal.aborted && draftRevision === revision) {
      status('Saran belum tersedia', error.message + ' Kamu tetap bisa mencoba menyimpan draft.', 'warn');
    }
  } finally {
    if (checking === controller) checking = null;
  }
}

function draftChanged() {
  draftRevision++;
  checking?.abort();
  referenceRequest?.abort();
  clearTimeout(timer);
  resetReview();
  renderCatalog(null);
  get('reference-status').textContent = '';
  get('reference-matches').replaceChildren();
  reference.disabled = !form.checkValidity();
  status('Menunggu data produk', 'Isi kolom wajib untuk memeriksa barang yang sama atau sejenis.', '');
  if (!reference.disabled) {
    status('Siap diperiksa', 'Pemeriksaan akan dijalankan untuk data produk yang kamu isi.', '');
    timer = setTimeout(checkDraft, 450);
  }
}

form.addEventListener('input', draftChanged);
form.addEventListener('submit', event => {
  event.preventDefault();
  if (!saving && form.reportValidity()) checkDraft();
});
save.onclick = async () => {
  if (save.disabled || !form.reportValidity()) return;
  const draft = prepareDraft();
  clearTimeout(timer);
  draftRevision++;
  checking?.abort();
  referenceRequest?.abort();
  saving = fields.disabled = check.disabled = true;
  updateSave();
  try {
    const result = await request('/v1/items', draft, AbortSignal.timeout(10000));
    if (result.matches) {
      renderCatalog(null);
      renderCheck(result);
    } else {
      form.reset();
      resetReview();
      renderCatalog(null);
      referenceRequest?.abort();
      get('reference-status').textContent = '';
      get('reference-matches').replaceChildren();
      reference.disabled = true;
      get('receipt-title').textContent = 'Tersimpan · ' + result.title;
      get('receipt-detail').textContent = 'SKU ' + result.sku + ' · ID ' + result.id + ' · ' + savedDate.format(new Date(result.created_at)) + (vectorStatus(result) ? ' · ' + vectorStatus(result) : '');
      get('save-receipt').hidden = false;
      loadSavedItems();
      status('Barang disimpan', 'SKU ' + result.sku + ' tersedia di master barang.', 'success');
    }
  } catch (error) {
    resetReview();
    loadSavedItems();
    status('Penyimpanan perlu diperiksa', error.message + ' Periksa SKU di Barang tersimpan sebelum mencoba lagi.', 'danger');
  } finally {
    saving = fields.disabled = check.disabled = false;
    updateSave();
  }
};

reference.onclick = async () => {
  if (!form.reportValidity() || saving) return;
  referenceRequest?.abort();
  const controller = new AbortController();
  referenceRequest = controller;
  const draft = prepareDraft();
  const query = Array.from([draft.title, draft.description].join(' ').trim()).slice(0, 256).join('');
  const params = new URLSearchParams({q:query, limit:5});
  get('reference-status').textContent = 'Mencari kandidat referensi…';
  get('reference-matches').replaceChildren();
  try {
    const response = await fetch('/v1/search?' + params, {signal:controller.signal});
    const data = await response.json();
    if (referenceRequest !== controller || controller.signal.aborted) return;
    if (!response.ok) throw Error('Katalog referensi belum tersedia.');
    get('reference-matches').replaceChildren(...data.items.map((item,index) => {
      const row = document.createElement('li');
      row.append(node('strong', 'Peringkat #' + (index+1), 'item-rank'), node('strong', item.title, 'item-match-name'),
        node('p', 'ASIN ' + item.asin + (Number.isFinite(item.score) ? ' · Skor Hybrid (RRF) ' + item.score.toFixed(4) : ''), 'item-match-spec'));
      if (item.description) {
        const detail = document.createElement('details');
        detail.append(node('summary', 'Lihat deskripsi'), node('p', item.description));
        row.append(detail);
      }
      return row;
    }));
    get('reference-status').textContent = data.items.length
      ? 'Bandingkan judul dan deskripsi kandidat dengan produk yang akan didaftarkan.'
      : 'Tidak ada referensi untuk produk ini.';
  } catch (error) {
    if (!controller.signal.aborted) get('reference-status').textContent = error.message;
  }
};

async function loadTuning() {
  try {
    const response = await fetch('/v1/items/tuning', {signal:AbortSignal.timeout(3500)});
    if (!response.ok) return;
    const data = await response.json();
    if (weightsChanged) return;
    initialWeights = data.weights;
    applyWeights(data.weights);
    calibrationStatus.textContent = 'Bobot aktif dari server. Kalibrasi menguji ' + data.profiles + ' kombinasi dengan validasi per keluarga produk.';
  } catch {
    // Local controls remain usable when the server is temporarily unavailable.
  }
}

updateSave();
loadCategories();
loadSavedItems();
loadTuning();

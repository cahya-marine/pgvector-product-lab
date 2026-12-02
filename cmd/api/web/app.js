'use strict';

const byId = (id) => document.getElementById(id);
const form = byId('search-form');
const query = byId('query');
const searchButton = byId('search-button');
const compareButton = byId('compare-button');
const comparison = byId('comparison');
const stage = byId('metric-stage');
const modeNames = { hybrid: 'Hybrid', ann: 'HNSW / ANN', lexical: 'Lexical', exact: 'Exact' };
const modeHints = {
  hybrid: 'Menggabungkan kemiripan makna dan kecocokan kata.',
  ann: 'Mencari kandidat serupa lewat indeks HNSW lalu mengurutkan ulang hasilnya.',
  lexical: 'Mencocokkan kata pada judul dan deskripsi. Cocok untuk nama atau kode produk.',
  exact: 'Menghitung kemiripan untuk seluruh produk yang lolos filter. Bisa lebih lama.',
};
const errors = {
  busy: 'API sedang penuh. Coba lagi sesaat.',
  catalog_unavailable: 'Katalog belum siap. Selesaikan impor dan jalankan make index.',
  embedding_unavailable: 'Layanan embedding belum siap. Lexical bisa dicoba jika katalog sudah tersedia.',
  database_unavailable: 'Pencarian gagal terhubung ke database.',
  timeout: 'Pencarian melewati batas waktu. Coba filter yang lebih sempit.',
};
const decimal = new Intl.NumberFormat('id-ID', { maximumFractionDigits: 1 });
const integer = new Intl.NumberFormat('id-ID');
const usd = new Intl.NumberFormat('en-US', { style: 'currency', currency: 'USD' });
const clock = new Intl.DateTimeFormat('id-ID', { hour: '2-digit', minute: '2-digit', second: '2-digit' });
const categoryLabels = Object.fromEntries([...byId('category').options].map((option) => [option.value, option.textContent]));
const session = [];
const filterKeys = ['category', 'min_price', 'max_price'];
const rankingEnabled = byId('search-rank-enabled');
const titleWeight = byId('search-title-weight');
const descriptionWeight = byId('search-description-weight');
const rankingPresets = [...form.querySelectorAll('[data-search-weights]')];
let tuningResult = null;
let tuningFrame = 0;
let lastSearch = null;
let lastResult = null;
let runtime = null;
let runtimeStale = false;
let pending = false;
let renderedCategories = '';
let refreshing = false;

function element(tag, text, className) {
  const node = document.createElement(tag);
  if (text !== undefined) node.textContent = text;
  if (className) node.className = className;
  return node;
}

function ms(value) {
  return Number.isFinite(value) ? `${decimal.format(value)} ms` : '—';
}

function bytes(value) {
  if (!Number.isFinite(value)) return '—';
  const units = ['B', 'KiB', 'MiB', 'GiB', 'TiB'];
  let unit = 0;
  while (value >= 1024 && unit < units.length - 1) {
    value /= 1024;
    unit++;
  }
  return `${decimal.format(value)} ${units[unit]}`;
}

function labelCategory(value) {
  return categoryLabels[value] || value.replaceAll('_', ' ');
}

function searchContext(params, mode) {
  const context = [`“${params.get('q')}”`, modeNames[mode]];
  if (params.has('category')) context.push(labelCategory(params.get('category')));
  if (params.has('min_price')) context.push(`min. ${usd.format(params.get('min_price'))}`);
  if (params.has('max_price')) context.push(`maks. ${usd.format(params.get('max_price'))}`);
  return context.join(' · ');
}

function traceLink(params, mode) {
  const destination = new URLSearchParams(params);
  destination.set('mode', mode);
  return '/architecture?' + destination + '#alur';
}

function drawResults(items, mode, params, tuningWindow = 0) {
  lastResult = { params, mode };
  const retrieval = new URLSearchParams(params);
  if (tuningWindow) retrieval.set('limit', tuningWindow);
  const href = traceLink(retrieval, mode);
  byId('result-trace-link').textContent = tuningWindow ? 'Lihat alur pengambilan kandidat ↗' : 'Lihat alur query ini ↗';
  for (const id of ['architecture-link', 'result-trace-link', 'explore-trace-link']) byId(id).href = href;
  byId('explore-trace-link').textContent = 'Buka trace pencarian terakhir ↗';
  byId('result-context').hidden = false;
  const context = searchContext(params, mode);
  byId('result-caption').textContent = tuningWindow && rankingEnabled.checked
    ? context + ' · Judul ' + titleWeight.value + ' / Deskripsi ' + descriptionWeight.value
    : context;
  const list = byId('results');
  list.hidden = items.length === 0;
  byId('empty-results').hidden = items.length > 0;
  byId('result-count').textContent = `${integer.format(items.length)} PRODUK`;
  const canWiden = !items.length && filterKeys.some((key) => params.has(key));
  byId('search-without-filters').hidden = !canWiden;
  if (!items.length) {
    byId('empty-title').textContent = 'Tidak ada produk yang cocok';
    byId('empty-detail').textContent = canWiden
      ? 'Jalankan query yang sama untuk semua kategori dan rentang harga.'
      : 'Coba kata kunci yang lebih umum atau gunakan nama produk dan mode Lexical.';
  }
  const openedScores = new Set([...list.querySelectorAll('.result-score[open]')].map(detail => detail.dataset.asin));
  list.replaceChildren(...items.map((item, index) => {
    const row = element('li');
    const product = element('div', undefined, 'product-main');
    product.append(element('h3', item.title), element('p', `${labelCategory(item.category)} · ${item.asin}`, 'product-identity'));
    if (item.description) {
      const detail = element('details');
      detail.append(element('summary', 'Deskripsi'), element('p', item.description));
      product.append(detail);
    }
    if (item.column_scores && rankingEnabled.checked) {
      const detail = element('details', undefined, 'result-score');
      detail.dataset.asin = item.asin;
      detail.open = openedScores.has(item.asin);
      detail.append(element('summary', `Rincian skor · #${item.base_rank} → #${index + 1}`));
      const scores = element('dl');
      scores.append(element('dt', 'Poin dasar'), element('dd', String(item.base_points)));
      for (const [key,label] of [['title','Judul'],['description','Deskripsi']]) {
        const score = item.column_scores[key];
        const matched = score.matched_terms.join(', ');
        scores.append(element('dt', label), element('dd',
          `+${score.points} dari maks. ${score.max_points} · ${score.matched_terms.length}/${score.total_terms} kata cocok${matched ? ' (' + matched + ')' : ''}`));
      }
      scores.append(element('dt', 'Poin akhir'), element('dd', String(item.final_points)));
      detail.append(scores);
      product.append(detail);
    }
    const meta = element('div', undefined, 'product-meta');
    meta.append(element('strong', item.price_usd == null ? 'Harga kosong' : usd.format(item.price_usd)));
    if (Number.isFinite(item.score)) {
      const type = { hybrid: 'RRF', lexical: 'FTS', ann: 'Cosine', exact: 'Cosine' }[mode];
      meta.append(element('small', `${type} ${item.score.toFixed(4)}`));
    }
    row.append(element('span', String(index + 1).padStart(2, '0'), 'result-position'), product, meta);
    return row;
  }));
}

function drawTiming(run) {
  byId('latest-timing').hidden = false;
  byId('timing-browser').textContent = ms(run.duration);
  byId('timing-total').textContent = ms(run.data?.timing_ms?.total);
  byId('timing-embedding').textContent = run.data && run.mode === 'lexical' ? 'Dilewati' : ms(run.data?.timing_ms?.embedding);
  byId('timing-db').textContent = ms(run.data?.timing_ms?.search_db);
  byId('telemetry-caption').textContent = `${modeNames[run.mode]} · ${run.data ? 'Berhasil' : 'Gagal'} · ${clock.format(run.time)}`;
}

function drawSession() {
  byId('session-note').textContent = session.length
    ? `${session.length} pengujian terakhir di tab ini. Durasi diukur dari browser.`
    : 'Latensi browser untuk pencarian di tab ini.';
  byId('session-rows').replaceChildren(...session.slice(0, 8).map((run) => {
    const row = element('li');
    const summary = element('span', `${clock.format(run.time)} · ${modeNames[run.mode]} · ${run.status || 'jaringan'} · ${run.query}`);
    row.append(summary, element('strong', ms(run.duration)));
    return row;
  }));
}

function searchWeights() {
  return {title: titleWeight.valueAsNumber, description: descriptionWeight.valueAsNumber};
}

function updateSearchRanking() {
  const enabled = rankingEnabled.checked;
  const settings = byId('search-rank-settings');
  settings.hidden = settings.disabled = !enabled;
  const weights = searchWeights();
  byId('search-title-points').textContent = weights.title;
  byId('search-description-points').textContent = weights.description;
  for (const preset of rankingPresets) {
    preset.setAttribute('aria-pressed', String(preset.dataset.searchWeights === weights.title + ',' + weights.description));
  }

  const status = byId('search-rank-status');
  if (!enabled) {
    status.textContent = 'Ubah prioritas judul dan deskripsi pada hasil pencarian.';
  } else if (tuningResult) {
    status.textContent = `Bobot diterapkan pada ${tuningResult.data.evaluated} kandidat dari pencarian terakhir.`;
  } else {
    status.textContent = 'Klik Cari produk untuk mengambil kandidat. Setelah itu, geser bobot untuk melihat perubahan urutan.';
  }
  if (tuningResult && !tuningFrame) {
    tuningFrame = requestAnimationFrame(() => {
      tuningFrame = 0;
      if (tuningResult) drawTunedResults();
    });
  }
}

function drawTunedResults() {
  const {data, params, mode} = tuningResult;
  const weights = rankingEnabled.checked ? searchWeights() : {title: 0, description: 0};
  const limit = Number(params.get('limit') || 10);
  drawResults(rankCandidates(data, weights).slice(0, limit), mode, params, data.window);
}

async function runSearch(params, mode, tuned = false) {
  const search = new URLSearchParams(params);
  search.set('mode', mode);
  if (mode === 'exact' || mode === 'lexical') {
    search.delete('candidates');
    search.delete('ef_search');
  }
  const run = { mode, query: search.get('q'), time: new Date(), status: 0 };
  const start = performance.now();
  try {
    const endpoint = tuned ? '/v1/search/rank' : '/v1/search';
    const options = {
      headers: { Accept: 'application/json' },
      signal: AbortSignal.timeout(mode === 'exact' ? 310000 : 70000),
    };
    if (tuned) {
      options.method = 'POST';
      options.headers['Content-Type'] = 'application/json';
      options.body = JSON.stringify({
        window: Math.min(50, Number(search.get('candidates') || 100)),
        column_weights: searchWeights(),
        include_candidates: true,
      });
    }
    const response = await fetch(endpoint + '?' + search, options);
    run.status = response.status;
    const payload = await response.json();
    if (response.ok && Array.isArray(payload.items)) {
      run.data = payload;
    } else {
      run.code = payload.code;
      run.error = errors[payload.code] || payload.message || `API mengembalikan HTTP ${run.status}.`;
    }
  } catch {
    run.error = run.status ? `Respons HTTP ${run.status} tidak dapat dibaca.` : 'API tidak dapat dihubungi dari browser.';
  }
  run.duration = performance.now() - start;
  const { mode: entryMode, query: entryQuery, time, status, duration } = run;
  session.unshift({ mode: entryMode, query: entryQuery, time, status, duration });
  if (session.length > 40) session.pop();
  drawSession();
  return run;
}

function parameters(needANN) {
  const text = query.value.trim();
  const length = Array.from(text).length;
  query.setCustomValidity(length < 1 || length > 256 ? 'Masukkan query dengan 1–256 karakter.' : '');
  const candidateInput = form.elements.namedItem('candidates');
  const limit = form.elements.namedItem('limit').valueAsNumber;
  candidateInput.setCustomValidity(needANN && candidateInput.valueAsNumber < limit ? 'Jumlah kandidat minimal sebesar Top K.' : '');
  const min = form.elements.namedItem('min_price');
  const max = form.elements.namedItem('max_price');
  max.setCustomValidity(min.valueAsNumber > max.valueAsNumber ? 'Harga maks. harus sama atau lebih besar dari harga min.' : '');
  if (!form.reportValidity()) return null;

  const values = new URLSearchParams({ q: text });
  for (const key of ['category', 'limit', 'candidates', 'ef_search', 'min_price', 'max_price']) {
    const input = form.elements.namedItem(key);
    if (!input.value) continue;
    const value = key === 'min_price' || key === 'max_price' ? input.valueAsNumber.toFixed(2) : input.value;
    values.set(key, value);
  }
  return values;
}

function setPending(value, operation = '') {
  pending = value;
  searchButton.disabled = compareButton.disabled = rankingEnabled.disabled = value;
  for (const button of document.querySelectorAll('[data-example], #retry-search, #try-lexical, #search-without-filters, #reset-filters')) {
    button.disabled = value;
  }
  searchButton.firstChild.nodeValue = operation === 'search' ? 'Mencari… ' : 'Cari produk ';
  compareButton.firstChild.nodeValue = operation === 'compare' ? 'Menguji… ' : 'Bandingkan ANN & Exact ';
  const progress = byId('search-progress');
  progress.hidden = operation !== 'search';
  progress.textContent = operation === 'search'
    ? `Mencari dengan ${modeNames[lastSearch.mode]}…${lastResult ? ' Hasil sebelumnya tetap tampil.' : ''}`
    : '';
  byId('results').setAttribute('aria-busy', String(operation === 'search'));
}

function searchError(run) {
  const target = byId('request-error');
  target.textContent = run
    ? run.error + (lastResult ? ' Hasil yang tampil berasal dari pencarian sebelumnya.' : '')
    : '';
  byId('search-failure').hidden = target.hidden = !run;
  byId('try-lexical').hidden = run?.code !== 'embedding_unavailable';
}

function updateFilters() {
  const count = filterKeys.filter((key) => form.elements.namedItem(key).value !== '').length;
  const badge = byId('filter-count');
  badge.hidden = byId('reset-filters').hidden = !count;
  badge.textContent = `${count} aktif`;
}

function setMode(mode) {
  form.elements.namedItem('mode').value = mode;
  byId('mode-help').textContent = modeHints[mode];
  form.elements.namedItem('candidates').setCustomValidity('');
}

function restoreSearch(params, mode) {
  query.value = params.get('q');
  query.setCustomValidity('');
  setMode(mode);
  for (const key of [...filterKeys, 'limit', 'candidates', 'ef_search']) {
    const input = form.elements.namedItem(key);
    input.value = params.get(key) ?? input.defaultValue ?? '';
    input.setCustomValidity('');
  }
  updateFilters();
}

async function executeSearch(params, mode) {
  if (pending) return;
  lastSearch = { params, mode };
  searchError();
  setPending(true, 'search');
  try {
    const run = await runSearch(params, mode, rankingEnabled.checked);
    drawTiming(run);
    if (run.data) {
      tuningResult = run.data.tuning_candidates?.length ? {data: run.data, params, mode} : null;
      if (!tuningResult) drawResults(run.data.items, mode, params);
      updateSearchRanking();
    } else {
      searchError(run);
    }
  } finally {
    setPending(false);
    refreshRuntime();
  }
}

function setSystem(state, text) {
  const status = byId('system-status');
  if (status.dataset.state !== state) status.dataset.state = state;
  if (status.lastElementChild.textContent !== text) status.lastElementChild.textContent = text;
}

function drawCategories(values) {
  if (!Array.isArray(values) || values.length === 0) return;
  const signature = values.join(',');
  if (signature === renderedCategories) return;
  renderedCategories = signature;
  const select = byId('category');
  const previous = select.value;
  select.replaceChildren(new Option('Semua kategori', ''), ...values.map((value) => new Option(labelCategory(value), value)));
  if (values.includes(previous)) select.value = previous;
  updateFilters();
}

function tableRow(label, values) {
  const row = element('tr');
  const heading = element('th', label);
  heading.scope = 'row';
  row.append(heading, ...values.map((value) => element('td', value)));
  return row;
}

function drawRuntime() {
  const modes = runtime?.modes || {};
  byId('runtime-rows').replaceChildren(...Object.entries(modeNames).map(([mode, name]) => {
    const entry = modes[mode];
    const timing = entry?.[stage.value];
    const count = (value) => value == null ? '—' : integer.format(value);
    return tableRow(name, [ms(timing?.p50), ms(timing?.p95), ms(timing?.p99), count(entry?.requests), count(entry?.failed)]);
  }));
  if (!runtime) return;
  const pool = runtime.db_pool;
  const entries = Object.values(modes);
  const inFlight = entries.reduce((sum, item) => sum + item.in_flight, 0);
  const canceled = entries.reduce((sum, item) => sum + item.canceled, 0);
  const busy = entries.reduce((sum, item) => sum + item.busy, 0);
  byId('runtime-summary').textContent = `${inFlight} aktif · pool DB ${pool.acquired}/${pool.max} dipakai · ${busy} ditolak karena penuh · ${canceled} batal`;
  byId('runtime-note').textContent = `${runtimeStale ? 'Metrik terakhir yang tersedia. ' : ''}Maks. ${runtime.sample_window} request sukses terakhir per mode untuk percentile. Jumlah request dan gagal dihitung sejak API mulai.`;
}

async function refreshRuntime() {
  if (refreshing || document.hidden || pending) return;
  refreshing = true;
  byId('refresh-runtime').disabled = true;
  try {
    const response = await fetch('/v1/observability', { signal: AbortSignal.timeout(3500) });
    if (!response.ok) throw new Error('runtime endpoint failed');
    const value = await response.json();
    const catalog = value.catalog;
    runtime = value;
    runtimeStale = false;
    drawCategories(catalog.categories);
    byId('catalog-count').textContent = Number.isFinite(catalog.committed_products) ? integer.format(catalog.committed_products) : '—';
    byId('index-size').textContent = bytes(catalog.index_bytes);
    if (catalog.status === 'unavailable') setSystem('error', 'Status katalog tidak tersedia');
    else if (!catalog.published) setSystem('warn', 'Katalog sedang disiapkan');
    else if (catalog.embedding === 'mismatch') setSystem('warn', 'Versi model berbeda');
    else if (catalog.embedding !== 'ready') setSystem('warn', 'Embedding belum siap');
    else setSystem('ready', 'Layanan siap');
  } catch {
    runtimeStale = true;
    setSystem('error', 'Metrik API tidak tersedia');
    if (!runtime) byId('runtime-summary').textContent = 'API belum mengembalikan metrik runtime.';
  } finally {
    drawRuntime();
    refreshing = false;
    byId('refresh-runtime').disabled = false;
  }
}

function drawComparison(ann, exact, params) {
  const reference = new Set(exact.data.items.map((item) => item.asin));
  const matches = ann.data.items.filter((item) => reference.has(item.asin)).length;
  const k = Number(params.get('limit') || 10);
  const recall = reference.size ? `${decimal.format(matches / reference.size * 100)}%` : '—';
  const heading = element('strong', `Recall@${k} · ${recall}`);
  const note = element('p', reference.size
    ? `${matches} dari ${reference.size} hasil Exact juga ditemukan oleh ANN.`
    : 'Exact tidak menemukan produk yang lolos filter.');
  const table = element('table');
  const head = element('thead');
  const headRow = element('tr');
  for (const title of ['Mode', 'Hasil', 'Database', 'Browser']) {
    const cell = element('th', title);
    cell.scope = 'col';
    headRow.append(cell);
  }
  head.append(headRow);
  const body = element('tbody');
  for (const run of [ann, exact]) {
    body.append(tableRow(modeNames[run.mode], [
      run.data.items.length, ms(run.data.timing_ms?.search_db), ms(run.duration),
    ]));
  }
  table.append(head, body);
  const wrapper = element('div', undefined, 'table-wrap');
  wrapper.append(table);
  const trace = element('a', 'Lihat alur varian ANN ↗', 'compare-trace-link');
  trace.href = traceLink(params, 'ann');
  comparison.replaceChildren(element('p', searchContext(params, 'ann')), heading, note, wrapper, trace);
}

form.addEventListener('invalid', (event) => {
  const details = event.target.closest('details');
  if (details) details.open = true;
}, true);
form.addEventListener('input', (event) => {
  event.target.setCustomValidity?.('');
  if (event.target.name === 'min_price') form.elements.namedItem('max_price').setCustomValidity('');
  if (event.target.name === 'limit') form.elements.namedItem('candidates').setCustomValidity('');
  if (filterKeys.includes(event.target.name)) updateFilters();
});
form.addEventListener('change', (event) => {
  if (event.target.name === 'mode') setMode(event.target.value);
  if (filterKeys.includes(event.target.name)) updateFilters();
});
form.addEventListener('submit', (event) => {
  event.preventDefault();
  if (pending) return;
  const mode = form.elements.namedItem('mode').value;
  const params = parameters(mode === 'ann' || mode === 'hybrid');
  if (params) executeSearch(params, mode);
});
for (const button of form.querySelectorAll('[data-example]')) {
  button.addEventListener('click', () => {
    query.value = button.dataset.example;
    query.setCustomValidity('');
    form.requestSubmit();
  });
}
byId('reset-filters').addEventListener('click', () => {
  for (const key of filterKeys) {
    const input = form.elements.namedItem(key);
    input.value = '';
    input.setCustomValidity('');
  }
  updateFilters();
  byId('search-filters').querySelector('summary').focus();
});
byId('retry-search').addEventListener('click', () => {
  if (pending || !lastSearch) return;
  restoreSearch(lastSearch.params, lastSearch.mode);
  executeSearch(lastSearch.params, lastSearch.mode);
});
byId('try-lexical').addEventListener('click', () => {
  if (pending || !lastSearch) return;
  restoreSearch(lastSearch.params, 'lexical');
  executeSearch(lastSearch.params, 'lexical');
});
byId('search-without-filters').addEventListener('click', () => {
  if (pending || !lastResult) return;
  const params = new URLSearchParams(lastResult.params);
  for (const key of filterKeys) params.delete(key);
  restoreSearch(params, lastResult.mode);
  executeSearch(params, lastResult.mode);
});

compareButton.addEventListener('click', async () => {
  if (pending) return;
  const params = parameters(true);
  if (!params) return;
  comparison.hidden = false;
  comparison.replaceChildren(element('p', 'Menguji HNSW / ANN…'));
  setPending(true, 'compare');
  try {
    const ann = await runSearch(params, 'ann');
    if (!ann.data) {
      comparison.replaceChildren(element('p', `ANN gagal. ${ann.error}`, 'notice'));
      return;
    }
    comparison.replaceChildren(element('p', 'ANN selesai. Menghitung Exact…'));
    const exact = await runSearch(params, 'exact');
    if (!exact.data) {
      comparison.replaceChildren(element('p', `Exact gagal. ${exact.error}`, 'notice'));
      return;
    }
    drawComparison(ann, exact, params);
  } finally {
    setPending(false);
    refreshRuntime();
  }
});

rankingEnabled.addEventListener('change', updateSearchRanking);
titleWeight.addEventListener('input', updateSearchRanking);
descriptionWeight.addEventListener('input', updateSearchRanking);
for (const preset of rankingPresets) {
  preset.addEventListener('click', () => {
    const [title, description] = preset.dataset.searchWeights.split(',');
    titleWeight.value = title;
    descriptionWeight.value = description;
    updateSearchRanking();
  });
}
updateSearchRanking();
byId('refresh-runtime').addEventListener('click', refreshRuntime);
stage.addEventListener('change', drawRuntime);
document.addEventListener('visibilitychange', refreshRuntime);
updateFilters();
drawRuntime();
refreshRuntime();
setInterval(refreshRuntime, 8000);

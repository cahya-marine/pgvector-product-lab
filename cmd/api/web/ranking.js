'use strict';
const byID = id => document.getElementById(id);
const form = byID('rank-form');
const rules = byID('rules');
const number = new Intl.NumberFormat('id-ID', {maximumFractionDigits:3});
const sign = value => value > 0 ? '+' + number.format(value) : number.format(value);
const titleWeight = byID('title-weight');
const descriptionWeight = byID('description-weight');
let tuningSnapshot = null;
let tuningFrame = 0;

function currentWeights() {
  return {title: titleWeight.valueAsNumber, description: descriptionWeight.valueAsNumber};
}

function setColumnWeights(title, description) {
  titleWeight.value = title;
  descriptionWeight.value = description;
  updateTuning();
}

function updateTuning() {
  const weights = currentWeights();
  byID('title-points').textContent = weights.title;
  byID('description-points').textContent = weights.description;
  for (const preset of document.querySelectorAll('[data-weights]')) {
    preset.setAttribute('aria-pressed', String(preset.dataset.weights === weights.title + ',' + weights.description));
  }
  if (tuningSnapshot && !tuningFrame) {
    tuningFrame = requestAnimationFrame(() => {
      tuningFrame = 0;
      if (tuningSnapshot) renderTuning(tuningSnapshot, currentWeights());
    });
  }
}

titleWeight.oninput = descriptionWeight.oninput = updateTuning;
for (const preset of document.querySelectorAll('[data-weights]')) {
  preset.onclick = () => setColumnWeights(...preset.dataset.weights.split(',').map(Number));
}
updateTuning();
const node = (tag, value, cls) => {
  const el = document.createElement(tag);
  el.textContent = value;
  if (cls) el.className = cls;
  return el;
};
function renumber() {
  [...rules.children].forEach((el, i) => { el.querySelector('legend').textContent = 'Aturan ' + (i + 1); });
  byID('add-rule').disabled = rules.children.length >= 8;
}
function addRule() {
  rules.append(byID('rule-template').content.cloneNode(true));
  renumber();
  return rules.lastElementChild;
}
addRule().querySelector('[name=max_usd]').value = '50';
byID('add-rule').onclick = () => { addRule().querySelector('input').focus(); };
rules.onclick = event => {
  if (event.target.matches('.remove-rule')) {
    event.target.closest('fieldset').remove();
    renumber();
    byID('add-rule').focus();
  }
};
function readRule(el, i) {
  const rule = {};
  for (const input of el.querySelectorAll('input')) {
    const value = input.value.trim();
    if (value) rule[input.name] = input.type === 'number' ? Number(value) : value;
  }
  if (Object.keys(rule).length < 2) throw Error('Isi minimal satu kondisi pada aturan ' + (i+1) + '.');
  if (!rule.points) throw Error('Poin pada aturan ' + (i+1) + ' harus lebih atau kurang dari nol.');
  if (rule.min_usd > rule.max_usd) throw Error('Periksa rentang harga pada aturan ' + (i+1) + '.');
  return rule;
}
function renderQuery(query, dbMS) {
  byID('live-sql').hidden = !query;
  byID('copy-sql-status').textContent = '';
  if (!query) return;
  byID('sql-duration').textContent = '· ' + number.format(dbMS) + ' ms';
  byID('datagrip-sql').value = query.datagrip_sql;
  byID('sql-template').textContent = query.sql_template;
  byID('sql-parameters').replaceChildren(...query.parameters.flatMap((value, i) => [
    node('dt', '$' + (i + 1)), node('dd', typeof value === 'string' ? JSON.stringify(value) : String(value))
  ]));
}
byID('copy-sql').onclick = async () => {
  const sql = byID('datagrip-sql');
  try {
    await navigator.clipboard.writeText(sql.value);
    byID('copy-sql-status').textContent = 'SQL disalin. Tempel dan jalankan seluruh blok di konsol DataGrip.';
  } catch {
    sql.focus();
    sql.select();
    byID('copy-sql-status').textContent = 'SQL dipilih. Tekan ⌘C atau Ctrl+C untuk menyalin.';
  }
};
function describeRule(rule) {
  const conditions = [];
  if (rule.title_contains) conditions.push('judul memuat “' + rule.title_contains + '”');
  if (rule.category) conditions.push('kategori ' + rule.category);
  if (rule.min_usd != null) conditions.push('harga ≥ USD ' + number.format(rule.min_usd));
  if (rule.max_usd != null) conditions.push('harga ≤ USD ' + number.format(rule.max_usd));
  return conditions.join(' dan ');
}

function scoreBreakdown(row, rules) {
  const table = node('table', '', 'score-breakdown');
  const body = table.createTBody();
  const add = (label, explanation, points) => {
    const line = body.insertRow();
    const heading = node('th', label);
    heading.scope = 'row';
    line.append(heading, node('td', explanation), node('td', points, 'points'));
  };
  add('Poin dasar', 'Posisi PostgreSQL #' + row.base_rank, number.format(row.base_points));
  if (row.column_scores) {
    for (const [key,label] of [['title','Judul'],['description','Deskripsi']]) {
      const score = row.column_scores[key];
      const matched = score.matched_terms.length ? ' · ' + score.matched_terms.join(', ') : '';
      add(label, score.matched_terms.length + '/' + score.total_terms + ' kata cocok' + matched + ' · maks. ' + score.max_points, sign(score.points));
    }
  }
  for (const id of row.matched_rules) {
    const rule = rules[id-1];
    add('Aturan ' + id, describeRule(rule), sign(rule.points));
  }
  add('Poin akhir', 'Posisi setelah ranking #' + row.final_rank, number.format(row.final_points));
  return table;
}

function renderTop(id, rows) {
  const list = byID(id);
  list.replaceChildren(...rows.map(row => {
    const entry = document.createElement('li');
    entry.append(node('span', row.title), node('strong', number.format(row.final_points) + ' poin'));
    return entry;
  }));
}

function renderTuning(snapshot, weights) {
  const rows = rankCandidates(snapshot.data, weights);
  const top = rows.slice(0, snapshot.comparisonSize);
  renderTop('tuned-top', top);
  const changes = top.filter((row,i) => row.asin !== snapshot.baseline[i].asin).length;
  const message = changes
    ? changes + ' dari ' + top.length + ' posisi teratas berubah setelah bobot kolom diterapkan.'
    : 'Urutan ' + top.length + ' produk teratas sama. Lihat poin di tiap daftar untuk membandingkan skornya.';
  if (byID('tuning-effect').textContent !== message) byID('tuning-effect').textContent = message;
  if (!snapshot.sample) renderRows(snapshot.data, rows.slice(0, snapshot.limit));
}

function startTuning(data, limit, sample = false) {
  const comparisonSize = Math.min(limit, 5, data.tuning_candidates.length);
  const baseline = rankCandidates(data, {title:0, description:0}).slice(0, comparisonSize);
  tuningSnapshot = {data, baseline, limit, comparisonSize, sample};
  byID('tuning-pool').textContent = sample
    ? 'Data ilustrasi · query “wireless headphones”. Bandingkan kedua daftar saat bobot berubah.'
    : 'Data PostgreSQL · ' + comparisonSize + ' teratas dari ' + data.evaluated + ' kandidat yang sama.';
  renderTop('baseline-top', baseline);
  renderTuning(tuningSnapshot, currentWeights());
}

function showSampleTuning() {
  const examples = [
    {asin:'a', title:'Wireless Headphones', base_rank:1, titleTerms:['wireless','headphones'], descriptionTerms:[]},
    {asin:'b', title:'Bluetooth Headset', base_rank:2, titleTerms:[], descriptionTerms:['wireless','headphones']},
    {asin:'c', title:'Studio Headphones', base_rank:3, titleTerms:['headphones'], descriptionTerms:['headphones']}
  ];
  const candidates = examples.map(product => ({
    asin: product.asin,
    title: product.title,
    base_rank: product.base_rank,
    base_points: examples.length - product.base_rank + 1,
    matched_rules: [],
    column_scores: {
      title: {matched_terms:product.titleTerms, total_terms:2},
      description: {matched_terms:product.descriptionTerms, total_terms:2}
    }
  }));
  startTuning({tuning_candidates:candidates, rules:[]}, candidates.length, true);
}

function render(data, q, limit) {
  const ms = v => number.format(v) + ' ms';
  const timing = data.timing_ms;
  renderQuery(data.database_query, timing.search_db);
  byID('metrics').replaceChildren();
  const metrics = [['Kandidat aktual', data.evaluated + ' / ' + data.window],
    ['Embedding', data.mode === 'lexical' ? 'Dilewati' : ms(timing.embedding)],
    ['Database', ms(timing.search_db)], ['Ranking Go', ms(timing.rerank ?? 0)], ['Total API', ms(timing.total)]];
  for (const [label,value] of metrics) {
    const metric = document.createElement('div');
    metric.append(node('dt',label),node('dd',value));
    byID('metrics').append(metric);
  }
  const counts = data.rule_match_counts.map((count, i) =>
    'Aturan ' + (i+1) + ' (' + sign(data.rules[i].points) + ', ' + describeRule(data.rules[i]) + ') cocok pada ' + count + ' kandidat');
  byID('matches').textContent = counts.join(' · ');
  byID('status').textContent = data.items.length
    ? data.items.length + ' hasil untuk “' + q + '” · ' + data.mode
    : 'Kandidat kosong untuk “' + q + '”. Coba query lain atau ganti metode pencarian.';
  if (data.tuning_candidates?.length) {
    startTuning(data, limit);
  } else {
    showSampleTuning();
    renderRows(data, data.items);
  }
  byID('out').hidden = false;
}

function renderRows(data, rows) {
  const expanded = new Set([...byID('ranked').querySelectorAll('details[open]')].map(detail => detail.parentElement.dataset.asin));
  byID('ranked').replaceChildren();
  for (const row of rows) {
    const el = document.createElement('li');
    el.className = 'rank-row';
    el.dataset.asin = row.asin;
    const moved = row.base_rank - row.final_rank;
    const movement = moved === 0 ? 'tetap' : (moved > 0 ? 'naik ' : 'turun ') + Math.abs(moved);
    el.append(node('span','#' + row.base_rank + ' → #' + row.final_rank + ' · ' + movement,'rank-move'),
      node('strong',row.title), node('span',row.category + ' · ' + (row.price_usd == null ? 'Harga tidak tersedia' : 'USD ' + number.format(row.price_usd)),'rank-meta'));
    const detail = document.createElement('details');
    const delta = row.final_points - row.base_points;
    detail.open = row.final_rank === 1 || expanded.has(row.asin);
    detail.append(
      node('summary', 'Rincian skor · ' + row.base_points + ' dasar, ' + sign(delta) + ' penyesuaian, ' + row.final_points + ' akhir'),
      scoreBreakdown(row, data.rules),
      node('p','ASIN ' + row.asin + ' · skor retrieval ' + Number(row.score).toPrecision(5)),
      node('p',row.description)
    );
    el.append(detail);
    byID('ranked').append(el);
  }
  const moved = rows.filter(row => row.final_rank !== row.base_rank);
  const entered = rows.filter(row => row.base_rank > rows.length);
  byID('live-finding').textContent = rows.length
    ? moved.length + ' dari ' + rows.length + ' hasil berpindah dari posisi awal PostgreSQL. ' +
      entered.length + ' produk masuk dari luar daftar awal.'
    : 'Tidak ada produk untuk dinilai.';
}

form.onsubmit = async event => {
  event.preventDefault();
  const button = byID('run');
  if (button.disabled) return;
  try {
    const q = form.elements.q.value.trim();
    const mode = form.elements.mode.value;
    const windowSize = Number(form.elements.window.value);
    const limit = Number(form.elements.limit.value);
    if (windowSize < limit) throw Error('Ukuran window harus sama atau lebih besar dari Top K.');
    const policy = {
      window: windowSize,
      rules: [...rules.children].map(readRule),
      column_weights: currentWeights(),
      include_candidates: true
    };
    const params = new URLSearchParams({q, mode, limit, candidates:Math.max(100,windowSize)});
    byID('status').textContent = 'Mengambil kandidat dan menghitung ranking…';
    button.disabled = true;
    const res = await fetch('/v1/search/rank?' + params, {method:'POST',
      headers:{'Content-Type':'application/json'}, body:JSON.stringify(policy)});
    const data = await res.json();
    if (!res.ok) throw Error(data.message || 'Permintaan gagal (HTTP ' + res.status + ').');
    byID('ranked').replaceChildren();
    render(data, q, limit);
  } catch (err) {
    const message = err instanceof TypeError ? 'Katalog PostgreSQL belum tersedia.' : err.message;
    byID('status').textContent = message + (tuningSnapshot.sample ? ' Kamu masih bisa mencoba data ilustrasi.' : ' Panel tetap menampilkan kandidat dari pencarian terakhir.');
  } finally {
    button.disabled = false;
  }
};

const demoTitleWeight = byID('demo-title-weight');
const demoPriceBonus = byID('demo-price-bonus');
function renderColumnDemo() {
  const titleWeight = Number(demoTitleWeight.value);
  const descriptionWeight = 100 - titleWeight;
  byID('demo-title-percent').textContent = titleWeight + '%';
  byID('demo-description-percent').textContent = descriptionWeight + '%';
  const products = [
    {name: 'A · Wireless Headphones (USD 80)', title: 0.90, description: 0.60, price: 80},
    {name: 'B · Bluetooth Headset (USD 39)', title: 0.75, description: 0.85, price: 39}
  ];
  const ranked = products.map(product => {
    const title = product.title * titleWeight / 100;
    const description = product.description * descriptionWeight / 100;
    const bonus = demoPriceBonus.checked && product.price <= 50 ? 0.05 : 0;
    return {product, title, description, bonus, total: Math.round((title + description + bonus) * 100000) / 100000};
  }).sort((a,b) => b.total - a.total);
  const body = byID('demo-column-rows');
  body.replaceChildren();
  for (const row of ranked) {
    const tr = body.insertRow();
    for (const value of [
      row.product.name,
      number.format(row.product.title) + ' × ' + titleWeight + '% = ' + number.format(row.title),
      number.format(row.product.description) + ' × ' + descriptionWeight + '% = ' + number.format(row.description),
      number.format(row.bonus),
      number.format(row.total)
    ]) {
      tr.insertCell().textContent = value;
    }
  }
  const [top, next] = ranked;
  byID('demo-column-finding').textContent = top.total === next.total
    ? 'Skor seri. Produk A mempertahankan posisi awal.'
    : top.product.name + ' di posisi pertama dengan skor ' + number.format(top.total) + '.';
}
demoTitleWeight.oninput = renderColumnDemo;
demoPriceBonus.onchange = renderColumnDemo;
renderColumnDemo();

showSampleTuning();

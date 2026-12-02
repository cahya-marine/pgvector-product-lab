'use strict';

const byId = (id) => document.getElementById(id);
const form = byId('experiment-form');
const scenarioInput = byId('scenario');
const progress = byId('experiment-progress');
const evidenceBox = byId('experiment-evidence');
const planBox = byId('plan-evidence');
const draft = byId('adr-draft');
const attach = byId('attach-evidence');
const experimentMeter = byId('experiment-meter');
const journeyForm = byId('journey-form');
const journeyMode = byId('journey-mode');
const replay = byId('journey-replay');
const replaySpeed = byId('journey-speed');
const traceCursor = byId('journey-cursor');
const traceStatus = byId('trace-status');
const journeyPlay = byId('journey-play');
const journeyPacket = byId('flow-packet');
const onlineSteps = [...byId('journey-steps').querySelectorAll('[data-flow]')];
const motion = window.matchMedia?.('(prefers-reduced-motion: reduce)');
let journeyStep = 'api';
let replayTimer = null;
let replayIndex = 0;
let traceController = null;
let traceEvents = [];
let catalogSnapshot = null;
const stageStates = new Map();
let packetAnimation = null;
const number = new Intl.NumberFormat('id-ID', { maximumFractionDigits: 2 });
const rounds = 3;
let latestEvidence = '';

const flow = {
  ingest: ['Batch dan checkpoint',
    'Worker membaca shard Parquet, membuat embedding produk, lalu menyimpan produk dan posisi baca dalam satu transaksi per batch.',
    'Batch yang lebih besar bisa meningkatkan throughput, tetapi menambah kebutuhan memori dan pekerjaan yang diulang ketika transaksi gagal.',
    'Ukur produk per detik, ukuran indeks, dan perilaku resume. Bandingkan ingest sebelum dan sesudah indeks dibangun.'],
  api: ['Batas beban pada API Go',
    'API memvalidasi filter dan parameter, membatasi request aktif dan Exact, lalu menggunakan timeout dan koneksi PostgreSQL yang dipool.',
    'Pool dan pembatas request melindungi DB. Di atas kapasitas, klien bisa mendapat 503. Pool yang terlalu besar bisa meningkatkan kompetisi di DB.',
    'Bandingkan p95 per tahap, tingkat gagal, dan pemakaian pool pada beberapa tingkat concurrency. Pisahkan pengukuran saat ingest dan saat katalog stabil.'],
  embed: ['Satu kontrak embedding',
    'MiniLM menghasilkan vektor 384 dimensi untuk produk dan query. API mengecek versi model terhadap katalog. Lexical melewati embedding.',
    'Embedding memberi pencarian semantik dengan biaya inferensi. Mengganti model memerlukan katalog embedding yang kompatibel dan pengujian ulang relevansi.',
    'Bandingkan waktu embedding dan DB. Uji kualitas pada query bahasa, sinonim, dan merek yang relevan dengan pengguna.'],

};

const scenarios = {
  accuracy: {
    title: 'Seberapa mahal recall tambahan?',
    question: 'Dengan katalog dan filter yang sama, berapa banyak top K Exact yang berhasil ditemukan ANN?',
    labels: ['Exact · full-precision', 'ANN · HNSW + rerank'],
    modes: ['exact', 'ann'],
    interpretation: 'Exact adalah acuan nearest-neighbor untuk embedding yang sama. Recall tinggi masih perlu divalidasi dengan penilaian relevansi pengguna.',
  },
  ef: {
    title: 'Berapa biaya eksplorasi indeks?',
    question: 'Apa yang berubah ketika ef_search dinaikkan dengan batas kandidat dan Top K tetap?',
    labels: ['ANN · ef_search 40', 'ANN · ef_search 200'],
    modes: ['ann', 'ann'],
    interpretation: 'Cek dulu apakah kedua plan memilih HNSW. Irisan hasil di sini menunjukkan perubahan hasil, sedangkan kenaikan recall perlu dibuktikan terhadap Exact.',
  },
  filter: {
    title: 'Kapan filter mengubah strategi planner?',
    question: 'Bagaimana rencana dan waktu DB berubah saat kategori atau harga menyempitkan kumpulan produk?',
    labels: ['ANN · tanpa filter', 'ANN · filter dari form'],
    modes: ['ann', 'ann'],
    interpretation: 'Bandingkan indeks, rows, dan buffers. Filter mengubah himpunan produk yang sah, sehingga perbandingan recall silang tidak digunakan.',
  },
  relevance: {
    title: 'Apakah fusi memperbaiki ranking?',
    question: 'Apa perubahan kandidat dan biaya DB saat ranking lexical digabung dengan ranking vektor?',
    labels: ['Lexical · FTS', 'Hybrid · lexical + ANN'],
    modes: ['lexical', 'hybrid'],
    interpretation: 'Periksa hasil berbeda dan skenario seperti model produk vs deskripsi kebutuhan. Irisan hanya mengukur kesamaan. Pakai label relevansi untuk memilih ranking.',
  },
};

function element(tag, content, className) {
  const node = document.createElement(tag);
  if (content !== undefined) node.textContent = content;
  if (className) node.className = className;
  return node;
}

const routeDetails = {
  hybrid: {
    retrieve: ['ANN + lexical', 'Jalankan dua cabang: pencarian kandidat semantik dan pencocokan teks. ANN bisa memakai HNSW. Cabang teks bisa memakai GIN.', 'Vektor 384D + teks query + filter', 'Kandidat ANN dan kandidat lexical',
      'Dua jalur retrieval memberi lebih banyak peluang menemukan produk yang relevan dan menambah pekerjaan database.',
      'Periksa apakah plan memilih HNSW atau filter B-tree di cabang ANN, serta GIN atau scan di cabang lexical.'],
    rank: ['Rerank + RRF', 'Urutkan ulang kandidat ANN dengan cosine float32. RRF menggabungkan urutan vektor dan lexical dengan kontribusi 1 / (60 + rank) per cabang.', 'Dua daftar kandidat', 'Top K menurut skor RRF',
      'RRF memberi kredit pada posisi tinggi di setiap cabang tanpa menyamakan skala skor FTS dan cosine.',
      'Gunakan query berlabel untuk menilai apakah Hybrid memperbaiki NDCG@K. Bandingkan p95 dengan Lexical.'],
  },
  ann: {
    retrieve: ['Kandidat ANN', 'PostgreSQL dapat memakai HNSW pada halfvec untuk mengambil kandidat. Filter selektif bisa membuat planner memilih B-tree dan sort.', 'Vektor 384D + filter + ef_search', 'Kandidat dari jalur yang dipilih planner',
      'Lab memakai m=16 dan ef_construction=64 saat build HNSW. Menaikkan ef_search saat query dapat memperluas pencarian dengan biaya waktu tambahan.',
      'Cek nama indeks, jumlah hasil, rows removed by filter, dan buffer pada plan. Bandingkan ef_search terhadap Exact.'],
    rank: ['Rerank float32', 'Hitung ulang cosine distance float32 pada kandidat yang ditemukan, lalu ambil Top K. Produk yang terlewat pada retrieval tetap di luar hasil.', 'Kandidat ANN', 'Top K berdasarkan cosine similarity',
      'Perhitungan ulang memberi skor float32 pada kandidat yang tersedia. Batas kandidat mengurangi biaya rerank.',
      'Ukur recall@K terhadap Exact dan waktu database pada kueri dan filter yang sama.'],
  },
  exact: {
    retrieve: ['Full-precision scan', 'Pakai cosine distance float32 pada seluruh produk yang lolos filter. Indeks kategori atau harga dapat membantu mengurangi baris yang diperiksa.', 'Vektor 384D + filter', 'Jarak cosine semua produk yang lolos filter',
      'Perhitungan vektor pada seluruh subset menjaga kelengkapan kandidat. Biaya naik saat lebih banyak produk lolos filter.',
      'Lihat actual rows dan scan yang dipilih planner. Bandingkan filter luas dengan filter sempit.'],
    rank: ['Urutkan cosine', 'Urutkan menurut cosine distance dan gunakan ASIN sebagai pemecah seri. Hasil menjadi acuan untuk mengukur recall ANN pada query yang sama.', 'Jarak cosine float32', 'Top K exact berdasarkan cosine similarity',
      'Full precision menjadi baseline ANN. Kedekatan embedding masih perlu dibuktikan relevansinya bagi pengguna.',
      'Gunakan hasil Exact untuk menghitung recall ANN. Gunakan label terpisah untuk menilai relevansi.'],
  },
  lexical: {
    retrieve: ['Postgres FTS', 'Ubah kata kunci menjadi tsquery dan cari kecocokan pada tsvector. Planner dapat memakai indeks GIN.', 'Teks query + filter', 'Produk yang cocok dengan tsquery',
      'Lexical bekerja baik untuk istilah presisi. Kecocokan bergantung pada teks dan konfigurasi FTS.',
      'Bandingkan hasil query SKU dengan deskripsi kebutuhan. Periksa penggunaan GIN dan baris kandidat.'],
    rank: ['Urutkan FTS', 'Urutkan hasil berdasarkan ts_rank_cd dan gunakan ASIN sebagai pemecah seri. Ini memprioritaskan kecocokan istilah pada dokumen teks.', 'Kecocokan teks produk', 'Top K menurut skor FTS',
      'Ranking kata mempertahankan sinyal nama atau kode produk. Produk yang lolos filter tapi tidak cocok dengan tsquery tidak masuk daftar.',
      'Nilai hasil query nama produk dan query semantik secara terpisah saat membandingkan dengan Hybrid.'],
  },
};

const flowLabels = {
  api: 'API Go', embed: 'Embedding', retrieve: 'Retrieval', rank: 'Ranking', ingest: 'Ingest',
};
const traceStateLabels = { started: 'Berjalan', completed: 'Selesai', skipped: 'Dilewati', failed: 'Gagal' };
const baseIO = {
  ingest: ['Shard Parquet dari Hugging Face', 'Produk, embedding, dan checkpoint PostgreSQL'],
  api: ['Teks query + mode + filter + Top K', 'Parameter tervalidasi dan batas waktu request'],
  embed: ['Teks query yang tervalidasi', 'Vektor 384D untuk pencarian semantik'],
};

function activeRoute() {
  return onlineSteps.map((button) => button.dataset.flow)
    .filter((key) => key !== 'embed' || journeyMode.value !== 'lexical');
}

function movePacket(from, to) {
  packetAnimation?.cancel();
  packetAnimation = null;
  journeyPacket.hidden = true;
  if (!from || !to || !journeyPacket.animate || motion?.matches) return;
  const track = byId('journey-steps').getBoundingClientRect();
  const point = (key) => {
    const icon = onlineSteps.find((button) => button.dataset.flow === key).querySelector('.flow-icon').getBoundingClientRect();
    const x = icon.left - track.left + icon.width / 2 - 4.5;
    const y = icon.top - track.top + icon.height / 2 - 4.5;
    return `translate(${x}px, ${y}px)`;
  };
  journeyPacket.hidden = false;
  packetAnimation = journeyPacket.animate([
    { transform: point(from), opacity: 0 },
    { opacity: 1, offset: .12 },
    { opacity: 1, offset: .82 },
    { transform: point(to), opacity: 0 },
  ], { duration: 430, easing: 'ease-in-out' });
  packetAnimation.onfinish = () => { journeyPacket.hidden = true; };
}

function drawFlow(key, animate = false) {
  const route = activeRoute();
  const details = routeDetails[journeyMode.value];
  const index = route.indexOf(key);
  const previous = journeyStep;
  journeyStep = key;
  const skipped = journeyMode.value === 'lexical' && key === 'embed';
  const [name, mechanism, tradeoff, evidence] = flow[key] || [];
  const detail = details[key];
  byId('flow-name').textContent = skipped ? 'Lexical langsung ke retrieval' : detail?.[0] || name;
  byId('flow-mechanism').textContent = skipped
    ? 'API meneruskan teks ke PostgreSQL untuk full-text search. Layanan MiniLM dilewati.'
    : detail?.[1] || mechanism;
  byId('flow-tradeoff').textContent = skipped
    ? 'Melewati embedding menghemat satu tahap inferensi. Pencarian bergantung pada kecocokan teks.'
    : detail?.[4] || tradeoff;
  byId('flow-evidence').textContent = skipped
    ? 'Pilih Lexical di halaman pencarian. Panel Performa akan menunjukkan embedding dilewati.'
    : detail?.[5] || evidence;
  const io = skipped ? ['Teks query', 'Teks diteruskan tanpa vektor'] : detail?.slice(2, 4) || baseIO[key];
  byId('flow-input').textContent = io[0];
  byId('flow-output').textContent = io[1];
  const stageLabel = key === 'ingest' ? 'Jalur offline' : skipped ? 'Dilewati di mode Lexical' : `Tahap ${index + 1} dari ${route.length}`;
  byId('flow-kind').textContent = `${stageLabel} · ${flowLabels[key]}`;
  byId('journey-position').textContent = stageLabel;
  byId('journey-announcement').textContent = `${stageLabel}, ${flowLabels[key]}`;
  byId('journey-embed-label').textContent = journeyMode.value === 'lexical' ? 'Dilewati' : 'Vektor 384D';
  byId('journey-retrieve-label').textContent = details.retrieve[0];
  byId('journey-rank-label').textContent = details.rank[0];

  for (const button of document.querySelectorAll('[data-flow]')) {
    const buttonKey = button.dataset.flow;
    const buttonIndex = route.indexOf(buttonKey);
    button.setAttribute('aria-pressed', String(buttonKey === key));
    const observed = stageStates.get(buttonKey);
    if (buttonIndex >= 0 || buttonKey === 'embed') drawNodeTrace(button, observed);
    button.dataset.past = String(buttonKey !== key && observed?.state === 'completed');
    button.dataset.skipped = String(buttonKey === 'embed' && buttonIndex < 0);
  }
  if (animate && previous !== key && route.includes(previous) && index >= 0) movePacket(previous, key);
  else if (previous !== key) movePacket();
  drawStageTrace(key);
}

function drawNodeTrace(button, observed) {
  button.dataset.traceState = observed?.state || '';
  const label = button.querySelector('.node-trace');
  label.textContent = observed
    ? traceStateLabels[observed.state] + (observed.state === 'completed' ? ' · +' + format(observed.elapsed_ms, ' ms') : '')
    : '';
  label.hidden = !observed;
}

function stageVisual() {
  return element('div', undefined, 'stage-visual');
}

function drawRequestVisual(data, state) {
  const visual = stageVisual();
  const chips = element('div', undefined, 'trace-chips');
  const labels = { mode: 'Mode', limit: 'Top K', category: 'Kategori', min_price: 'Min. USD', max_price: 'Maks. USD', candidates: 'Kandidat', ef_search: 'ef_search' };
  for (const [key, label] of Object.entries(labels)) {
    if (Object.hasOwn(data, key)) chips.append(element('span', `${label} · ${data[key]}`));
  }
  visual.append(element('p', `“${data.query}”`, 'trace-query-value'), chips, element('p', state === 'completed'
    ? 'Katalog siap. Parameter diteruskan ke tahap berikutnya.'
    : 'Parameter diterima. API sedang memeriksa kesiapan katalog.', 'hint'));
  return visual;
}

function drawEmbeddingVisual(values) {
  const visual = stageVisual();
  const svgNS = 'http://www.w3.org/2000/svg';
  const svg = document.createElementNS(svgNS, 'svg');
  svg.setAttribute('viewBox', '0 0 320 90');
  svg.setAttribute('aria-hidden', 'true');
  const baseline = document.createElementNS(svgNS, 'path');
  baseline.setAttribute('d', 'M0 45H320');
  baseline.setAttribute('class', 'vector-axis');
  svg.append(baseline);
  const scale = Math.max(...values.map(Math.abs), 0.000001);
  const labels = element('ol', undefined, 'vector-labels');
  values.forEach((value, index) => {
    const magnitude = Math.abs(value) / scale * 38;
    const bar = document.createElementNS(svgNS, 'rect');
    bar.setAttribute('x', String(index * 40 + 10));
    bar.setAttribute('y', String(value >= 0 ? 45 - magnitude : 45));
    bar.setAttribute('width', '20');
    bar.setAttribute('height', String(magnitude));
    bar.setAttribute('rx', '2');
    bar.setAttribute('class', value < 0 ? 'vector-bar vector-negative' : 'vector-bar');
    svg.append(bar);
    const label = element('li');
    label.append(element('span', `v${index + 1}`), element('code', value.toFixed(4)));
    labels.append(label);
  });
  const numbers = element('details');
  numbers.append(element('summary', '8 nilai awal (angka)'), element('code', `[${values.map((value) => value.toFixed(6)).join(', ')}]`));
  visual.append(element('p', 'Delapan komponen awal vektor', 'trace-visual-label'), svg, labels,
    element('p', 'Garis tengah = 0. Skala mengikuti magnitudo terbesar dari delapan komponen ini.', 'hint'), numbers);
  return visual;
}

function drawDatabaseVisual(snapshot) {
  const visual = stageVisual();
  const data = snapshot.data;
  const completed = snapshot.state === 'completed';
  const track = element('ol', undefined, 'database-track');
  const cards = [
    ['SQL berparameter', 'Disiapkan oleh API', 'completed'],
    ['PostgreSQL', completed ? 'Eksekusi dan ranking selesai' : 'Menjalankan query', snapshot.state],
    ['Baris hasil', completed ? `${data.returned} dikembalikan` : 'Menunggu hasil', completed ? 'completed' : 'pending'],
  ];
  for (const [title, note, state] of cards) {
    const card = element('li');
    card.dataset.state = state;
    card.append(element('strong', title), element('small', note));
    track.append(card);
  }
  visual.append(track);
  return visual;
}

function drawStageTrace(stage) {
  const box = byId('stage-trace');
  const snapshot = stageStates.get(stage);
  box.replaceChildren();
  box.hidden = !snapshot && stage !== 'ingest';
  if (stage === 'ingest') {
    box.append(element('strong', 'Katalog tersimpan'));
    box.append(element('p', Number.isFinite(catalogSnapshot?.committed_products)
      ? `${format(catalogSnapshot.committed_products)} produk telah diimpor ke PostgreSQL. Lihat contoh baris pada hasil trace setelah menjalankan query.`
      : 'Jumlah produk tersimpan belum bisa dibaca dari database.'));
    return;
  }
  if (!snapshot) return;
  const state = traceStateLabels[snapshot.state];
  box.append(element('strong', `${state} · +${format(snapshot.elapsed_ms, ' ms')} sejak trace dimulai`));
  const data = snapshot.data;
  if (snapshot.state === 'failed') {
    box.append(element('p', traceError(data)));
    return;
  }
  if (stage === 'api' && data.query) box.append(drawRequestVisual(data, snapshot.state));
  if (stage === 'embed' && data.first_values) {
    box.append(element('p', `${data.dimensions} dimensi · ${format(data.duration_ms, ' ms')} · ${data.model_version}`),
      drawEmbeddingVisual(data.first_values));
  } else if (stage === 'embed' && snapshot.state === 'started') {
    box.append(element('p', 'Model sedang mengubah teks query menjadi vektor.', 'hint'));
  }
  if (stage === 'retrieve' && data.sql_template) {
    box.append(drawDatabaseVisual(snapshot));
    if (Number.isFinite(data.returned)) {
      box.append(element('p', `Query, ranking SQL, dan pengambilan hasil: ${format(data.duration_ms, ' ms')} · ${data.returned} baris.`));
    }
    const sql = element('details');
    sql.append(element('summary', 'SQL yang dijalankan (parameter terpisah)'), element('pre', data.sql_template));
    box.append(sql);
  }
  if (stage === 'rank' && data.timing_ms) {
    box.append(element('p', `Total trace ${format(data.timing_ms.total, ' ms')}. Urutan dan skor dihitung di statement PostgreSQL yang sama dengan retrieval.`));
    if (data.items.length) {
      const link = element('a', 'Lihat urutan, skor, dan deskripsi produk ↓', 'trace-result-link');
      link.href = '#trace-results';
      box.append(link);
    }
  }
}

const scoreLabels = { ann: 'Cosine', exact: 'Cosine', hybrid: 'RRF', lexical: 'FTS' };
const traceUSD = new Intl.NumberFormat('en-US', { style: 'currency', currency: 'USD' });

function drawTraceProducts(result) {
  byId('trace-results').hidden = false;
  byId('trace-count').textContent = `${result.items.length} PRODUK`;
  const list = byId('trace-products');
  if (!result.items.length) {
    list.replaceChildren(element('li', 'PostgreSQL tidak mengembalikan produk untuk query dan filter ini.'));
    return;
  }
  list.replaceChildren(...result.items.map((product, index) => {
    const row = element('li');
    const details = element('details');
    details.open = index === 0;
    const score = Number.isFinite(product.score) ? `${scoreLabels[result.mode]} ${product.score.toFixed(6)}` : '';
    const price = product.price_usd == null ? 'Harga kosong' : traceUSD.format(product.price_usd);
    const summary = element('summary');
    const title = element('span', undefined, 'trace-product-title');
    title.append(element('span', `#${index + 1}`, 'trace-product-rank'), element('span', product.title));
    summary.append(title);
    if (score) summary.append(element('code', score, 'trace-product-score'));
    details.append(
      summary,
      element('p', `ASIN ${product.asin} · ${product.category} · ${price}`, 'product-identity'),
      element('p', product.description || 'Kolom deskripsi untuk produk ini kosong.'),
    );
    row.append(details);
    return row;
  }));
}

function traceError(data) {
  const messages = {
    catalog_unavailable: 'Katalog belum dipublikasikan. Selesaikan seed dan pembuatan indeks.',
    database_unavailable: 'Database tidak tersedia untuk trace.',
    embedding_unavailable: 'Layanan embedding belum siap. Lexical melewati tahap ini.',
    timeout: 'Trace melewati batas waktu pencarian.',
    busy: 'Slot pencarian sedang penuh. Coba lagi setelah request aktif selesai.',
  };
  return messages[data?.code] || data?.message || 'Trace tidak dapat dijalankan.';
}

function traceMessage(message, state = '') {
  traceStatus.textContent = message;
  traceStatus.dataset.state = state;
}

function recordStage(event) {
  if (!Object.hasOwn(flowLabels, event.stage) || !['started', 'completed', 'skipped', 'failed'].includes(event.state)) {
    throw new Error('Event trace tidak dikenali.');
  }
  const previous = stageStates.get(event.stage);
  stageStates.set(event.stage, { ...event, data: { ...previous?.data, ...event.data } });
}

function applyTrace(event) {
  recordStage(event);
  if (event.state === 'skipped') {
    drawNodeTrace(onlineSteps.find((button) => button.dataset.flow === event.stage), event);
    return;
  }
  drawFlow(event.stage, true);
  if (event.stage === 'rank' && event.state === 'completed') drawTraceProducts(event.data);
}

function updateReplay() {
  const available = !traceController && traceEvents.length > 0;
  replay.disabled = replaySpeed.disabled = traceCursor.disabled = !available;
  byId('trace-timeline').hidden = !available;
  traceCursor.max = Math.max(1, traceEvents.length);
  traceCursor.value = replayIndex;
  const point = traceEvents[replayIndex - 1];
  const position = `${replayIndex}/${traceEvents.length}`;
  const label = point ? `${position} · ${flowLabels[point.stage]} · ${traceStateLabels[point.state]} · +${format(point.elapsed_ms, ' ms')}`
    : `${position} · Awal trace`;
  byId('journey-cursor-label').textContent = label;
  traceCursor.setAttribute('aria-valuetext', label);
  replay.textContent = replayTimer !== null ? 'Jeda replay' : replayIndex > 0 && replayIndex < traceEvents.length
    ? 'Lanjutkan replay' : 'Putar ulang trace';
}

function stopReplay() {
  window.clearTimeout(replayTimer);
  replayTimer = null;
  movePacket();
  updateReplay();
}

function resetTraceView() {
  stageStates.clear();
  byId('trace-results').hidden = true;
  byId('trace-products').replaceChildren();
  drawFlow('api');
}

function seekTrace(index) {
  stopReplay();
  replayIndex = index;
  stageStates.clear();
  const prefix = traceEvents.slice(0, index);
  prefix.forEach(recordStage);
  const selected = prefix.at(-1);
  drawFlow(selected?.stage || 'api');
  const result = stageStates.get('rank');
  if (result?.state === 'completed') {
    drawTraceProducts(result.data);
  } else {
    byId('trace-results').hidden = true;
    byId('trace-products').replaceChildren();
  }
  traceMessage('Meninjau event yang terekam. Geser posisi untuk melihat tahap lain.');
  updateReplay();
}

function replayStep() {
  applyTrace(traceEvents[replayIndex++]);
  if (replayIndex < traceEvents.length) {
    replayTimer = window.setTimeout(replayStep, 950 / Number(replaySpeed.value));
  } else {
    replayTimer = null;
    const last = traceEvents.at(-1);
    traceMessage(last.state === 'failed' ? 'Replay selesai pada tahap gagal.' : 'Replay selesai. Pilih tahap untuk memeriksa buktinya.',
      last.state === 'failed' ? 'failed' : '');
  }
  updateReplay();
}

async function readTrace(response, onEvent) {
  const reader = response.body.getReader();
  const decoder = new TextDecoder();
  let buffer = '';
  try {
    while (true) {
      const { done, value } = await reader.read();
      buffer += decoder.decode(value, { stream: !done });
      let newline = buffer.indexOf('\n');
      while (newline !== -1) {
        const line = buffer.slice(0, newline);
        if (line.trim()) onEvent(JSON.parse(line));
        buffer = buffer.slice(newline + 1);
        newline = buffer.indexOf('\n');
      }
      if (done) break;
    }
    if (buffer.trim()) onEvent(JSON.parse(buffer));
  } finally {
    reader.releaseLock();
  }
}

async function startTrace() {
  if (traceController || !journeyForm.reportValidity()) return;
  const params = new URLSearchParams();
  for (const input of journeyForm.elements) {
    if (!input.name || !input.value.trim()) continue;
    if ((journeyMode.value === 'lexical' || journeyMode.value === 'exact') && ['candidates', 'ef_search'].includes(input.name)) continue;
    const value = input.name.endsWith('_price') ? input.valueAsNumber.toFixed(2) : input.value.trim();
    params.set(input.name, value);
  }
  const length = Array.from(params.get('q') || '').length;
  if (length < 1 || length > 256) {
    traceMessage('Masukkan query dengan 1–256 karakter.', 'failed');
    return;
  }
  stopReplay();
  traceEvents = [];
  replayIndex = 0;
  resetTraceView();
  const controller = new AbortController();
  traceController = controller;
  journeyMode.disabled = true;
  for (const input of journeyForm.querySelectorAll('input')) input.readOnly = true;
  byId('journey-play-icon').textContent = '■';
  byId('journey-play-label').textContent = 'Batalkan trace';
  updateReplay();
  traceMessage('Menunggu event pertama dari API Go…', 'live');
  const deadline = window.setTimeout(() => controller.abort('deadline'), journeyMode.value === 'exact' ? 310000 : 70000);
  try {
    const response = await fetch('/v1/search/trace?' + params, { signal: controller.signal });
    if (!response.ok) throw new Error(traceError(await response.json()));
    if (!response.body || !response.headers.get('Content-Type')?.startsWith('application/x-ndjson')) {
      throw new Error('API tidak mengirim stream trace yang dapat dibaca.');
    }
    await readTrace(response, (event) => {
      applyTrace(event);
      traceEvents.push(event);
      if (event.state === 'failed') traceMessage(traceError(event.data), 'failed');
      else if (event.state !== 'skipped') traceMessage(`${flowLabels[event.stage]} · +${format(event.elapsed_ms, ' ms')}`, 'live');
    });
    const last = traceEvents.at(-1);
    if (last?.stage === 'rank' && last.state === 'completed') {
      traceMessage('Trace selesai. Klik tahap untuk memeriksa data atau putar ulang alurnya.');
    } else if (last?.state !== 'failed') {
      throw new Error('Koneksi berakhir sebelum trace selesai.');
    }
  } catch (error) {
    const message = controller.signal.aborted
      ? controller.signal.reason === 'deadline' ? 'Browser menghentikan trace karena batas waktu.' : 'Trace dibatalkan.'
      : error.message;
    traceMessage(message, 'failed');
  } finally {
    window.clearTimeout(deadline);
    controller.abort();
    traceController = null;
    journeyMode.disabled = false;
    for (const input of journeyForm.querySelectorAll('input')) input.readOnly = false;
    replayIndex = traceEvents.length;
    byId('journey-play-icon').textContent = '▶';
    byId('journey-play-label').textContent = 'Jalankan trace';
    updateReplay();
  }
}

function drawScenario() {
  const scenario = scenarios[scenarioInput.value];
  byId('scenario-title').textContent = scenario.title;
  byId('scenario-question').textContent = scenario.question;
  byId('variant-a').textContent = scenario.labels[0];
  byId('variant-b').textContent = scenario.labels[1];
  byId('scenario-interpretation').textContent = scenario.interpretation;
  form.elements.namedItem('ef_search').disabled = scenarioInput.value === 'ef';
}

function experimentParams(key) {
  const params = new URLSearchParams();
  for (const field of ['q', 'category', 'min_price', 'max_price', 'limit', 'candidates', 'ef_search']) {
    const input = form.elements.namedItem(field);
    if (input.disabled || !input.value.trim()) continue;
    params.set(field, input.type === 'number' && field.endsWith('_price') ? input.valueAsNumber.toFixed(2) : input.value.trim());
  }
  const queryLength = Array.from(params.get('q') || '').length;
  if (queryLength < 1 || queryLength > 256) throw new Error('Masukkan query dengan 1–256 karakter.');
  if (Number(params.get('candidates')) < Number(params.get('limit'))) throw new Error('Jumlah kandidat minimal sebesar Top K.');
  if (params.has('min_price') && params.has('max_price') && Number(params.get('min_price')) > Number(params.get('max_price'))) {
    throw new Error('Harga maksimum harus sama atau lebih besar dari harga minimum.');
  }
  const filterKeys = ['category', 'min_price', 'max_price'];
  if (key === 'filter' && !filterKeys.some((name) => params.has(name))) throw new Error('Isi kategori atau batas harga untuk membandingkan filter.');
  return scenarios[key].modes.map((mode, i) => {
    const variant = new URLSearchParams(params);
    variant.set('mode', mode);
    if (key === 'ef') variant.set('ef_search', i === 0 ? '40' : '200');
    if (key === 'filter' && i === 0) filterKeys.forEach((name) => variant.delete(name));
    if (mode === 'exact' || mode === 'lexical') {
      variant.delete('ef_search');
      variant.delete('candidates');
    }
    return variant;
  });
}

async function request(path, params, timeout) {
  const response = await fetch(path + (params ? '?' + params : ''), { signal: AbortSignal.timeout(timeout) });
  const payload = await response.json();
  if (!response.ok) {
    const help = {
      catalog_unavailable: 'Katalog belum siap. Jalankan seed dan buat indeks.',
      embedding_unavailable: 'Layanan embedding belum siap.',
      busy: 'Kapasitas request penuh.',
      timeout: 'Query mencapai batas waktu.',
    };
    throw new Error(`HTTP ${response.status} · ${help[payload.code] || payload.message || 'Request gagal.'}`);
  }
  return payload;
}

function median(values) {
  const sorted = values.filter(Number.isFinite).sort((a, b) => a - b);
  if (!sorted.length) return null;
  const mid = Math.floor(sorted.length / 2);
  return sorted.length % 2 ? sorted[mid] : (sorted[mid - 1] + sorted[mid]) / 2;
}

function format(value, unit = '') {
  return Number.isFinite(value) ? number.format(value) + unit : '—';
}

function table(headers, rows) {
  const grid = element('table');
  const head = element('thead');
  const headerRow = element('tr');
  for (const label of headers) {
    const cell = element('th', label);
    cell.scope = 'col';
    headerRow.append(cell);
  }
  head.append(headerRow);
  const body = element('tbody');
  for (const [label, ...cells] of rows) {
    const row = element('tr');
    const cell = element('th', label);
    cell.scope = 'row';
    row.append(cell, ...cells.map((value) => element('td', value)));
    body.append(row);
  }
  grid.append(head, body);
  const wrap = element('div', undefined, 'table-wrap');
  wrap.append(grid);
  return wrap;
}

function drawEvidence(key, variants, runs, failures) {
  const scenario = scenarios[key];
  const last = runs.map((run) => run.at(-1));
  const dbMedians = runs.map((run) => median(run.map((r) => r.timing_ms.search_db)));
  const sums = runs.map((run, i) => [
    scenario.labels[i], `${run.length}/${rounds}`,
    format(median(run.map((r) => r.browserMS)), ' ms'),
    format(median(run.map((r) => r.timing_ms.total)), ' ms'),
    variants[i].get('mode') === 'lexical' ? 'Dilewati' : format(median(run.map((r) => r.timing_ms.embedding)), ' ms'),
    format(dbMedians[i], ' ms'),
    last[i] ? String(last[i].items.length) : '—',
  ]);
  evidenceBox.replaceChildren(
    element('h3', 'Bukti eksperimen'),
    table(['Varian', 'Sukses', 'Browser p50', 'API p50', 'Embed p50', 'DB p50', 'Hasil terakhir'], sums),
    element('p', 'Median dihitung dari request sukses. Tiga sampel memberi sinyal awal. Validasi p95 dan kapasitas dengan beban representatif.', 'evidence-note'),
  );
  if (dbMedians.every(Number.isFinite)) {
    const chart = element('div', undefined, 'evidence-bars');
    chart.append(element('strong', 'Waktu database (median)'));
    const max = Math.max(...dbMedians, 1);
    dbMedians.forEach((value, i) => {
      const line = element('div');
      const meter = element('meter');
      meter.max = max;
      meter.value = value;
      meter.setAttribute('aria-label', scenario.labels[i] + ', waktu database');
      line.append(element('span', i ? 'Varian B' : 'Varian A'), meter, element('strong', format(value, ' ms')));
      chart.append(line);
    });
    evidenceBox.insertBefore(chart, evidenceBox.children[1]);
  }
  let overlap = '';
  if (last.every(Boolean) && key !== 'filter') {
    const [a, b] = last.map((run) => new Set(run.items.map((item) => item.asin)));
    const common = [...b].filter((asin) => a.has(asin)).length;
    if (key === 'accuracy') {
      overlap = a.size
        ? `Recall@${variants[0].get('limit')}: ${format(common / a.size * 100, '%')} (${common}/${a.size} hasil Exact pada pengukuran terakhir).`
        : 'Recall tidak terdefinisi karena Exact tidak mengembalikan produk.';
    } else {
      overlap = `Irisan hasil terakhir: ${common} ASIN dari ${a.size} hasil A dan ${b.size} hasil B.`;
    }
    evidenceBox.append(element('p', overlap, 'evidence-note'));
  }
  if (failures.length) evidenceBox.append(element('p', failures.join(' · '), 'notice'));

  const products = element('details', undefined, 'sql-detail');
  products.append(element('summary', 'Lihat 5 produk teratas per varian'));
  last.forEach((run, i) => {
    products.append(element('h3', scenario.labels[i]));
    const list = element('ol');
    for (const item of run?.items.slice(0, 5) || []) list.append(element('li', `${item.title} · ${item.asin}`));
    products.append(list.children.length ? list : element('p', 'Tidak ada hasil untuk ditampilkan.', 'hint'));
  });
  evidenceBox.append(products);
  evidenceBox.hidden = false;

  if (!runs.some((run) => run.length)) return '';
  const lines = variants.map((params, i) => {
    const controls = [...params].filter(([name]) => name !== 'q').map(([name, value]) => `${name}=${value}`).join(', ');
    return `- ${sums[i][0]} (${controls}). Sukses ${sums[i][1]}, browser ${sums[i][2]}, API ${sums[i][3]}, embedding ${sums[i][4]}, DB ${sums[i][5]}, hasil terakhir ${sums[i][6]}.`;
  });
  return [`### Pengukuran ${new Date().toLocaleString('id-ID')}`, `Query: ${variants[0].get('q')}`, ...lines, overlap,
    failures.length ? `Kegagalan: ${failures.join(' · ')}` : ''].filter(Boolean).join('\n');
}

function planIndexes(node, indexes = new Set()) {
  if (node['Index Name'] && node['Actual Loops'] !== 0) indexes.add(node['Index Name']);
  for (const child of node.Plans || []) planIndexes(child, indexes);
  return indexes;
}

function planTree(node, analyzed, root = false) {
  const rows = `estimasi ${format(node['Plan Rows'])}`;
  const actual = analyzed ? ` · aktual/loop ${format(node['Actual Rows'])} · loop ${format(node['Actual Loops'])}` : '';
  const indexes = [node['Index Name'], node['Relation Name'], node['Subplan Name']].filter(Boolean);
  const details = element('details');
  details.open = root;
  const summary = [node['Node Type'], ...indexes].join(' · ');
  details.append(element('summary', summary), element('p', rows + actual, 'hint'));
  if (analyzed) {
    const io = ['Shared Hit Blocks', 'Shared Read Blocks', 'Temp Read Blocks', 'Temp Written Blocks'];
    const labels = ['shared hit', 'shared read', 'temp read', 'temp written'];
    const stats = io.map((field, i) => `${labels[i]} ${format(node[field])}`);
    if (Number.isFinite(node['Rows Removed by Filter'])) stats.push(`terfilter/loop ${format(node['Rows Removed by Filter'])}`);
    details.append(element('p', stats.join(' · '), 'hint'));
  }
  if (node.Plans?.length) {
    const children = element('div', undefined, 'plan-tree');
    for (const child of node.Plans) children.append(planTree(child, analyzed));
    details.append(children);
  }
  return details;
}

function drawPlan(label, data, error, showSQL = true) {
  const panel = element('article', undefined, 'card');
  panel.append(element('p', data?.analyzed ? 'ACTUAL PLAN' : 'QUERY PLAN', 'section-kicker'), element('h3', label));
  if (!data) {
    panel.append(element('p', error, 'notice'));
    return panel;
  }
  const report = data.explain;
  const indexes = [...planIndexes(report.Plan)];
  panel.append(element('p', indexes.length ? indexes.join(' · ') : 'Tidak ada indeks yang teridentifikasi pada jalur ini.', 'hint'));
  if (data.analyzed) {
    panel.append(element('p', `Planner ${format(report['Planning Time'], ' ms')} · Eksekusi PostgreSQL ${format(report['Execution Time'], ' ms')}. Buffer node induk mencakup anaknya.`, 'hint'));
  } else {
    panel.append(element('p', 'Estimasi planner. Aktifkan actual rows & buffers untuk menguji estimasinya.', 'hint'));
  }
  const tree = element('div', undefined, 'plan-tree');
  tree.append(planTree(report.Plan, data.analyzed, true));
  panel.append(tree);
  if (showSQL) {
    const sql = element('details', undefined, 'sql-detail');
    sql.append(element('summary', 'SQL yang digunakan API'), element('pre', data.sql_template));
    panel.append(sql);
  }
  return panel;
}

async function runtimeStatus() {
  const chip = byId('arch-status');
  try {
    const { catalog } = await request('/v1/observability', null, 3500);
    catalogSnapshot = catalog;
    document.dispatchEvent(new CustomEvent('catalog-status', { detail: catalog }));
    if (journeyStep === 'ingest') drawStageTrace('ingest');
    chip.dataset.state = catalog.published && catalog.embedding === 'ready' ? 'ready' : 'warn';
    chip.lastElementChild.textContent = !catalog.published ? 'Katalog belum siap' :
      catalog.embedding === 'ready' ? `${format(catalog.committed_products)} produk · siap` : 'Embedding belum siap';
    if (catalog.categories?.length) {
      byId('arch-categories').replaceChildren(...catalog.categories.map((value) => new Option(value, value)));
    }
    return catalog;
  } catch {
    document.dispatchEvent(new CustomEvent('catalog-status'));
    chip.dataset.state = 'error';
    chip.lastElementChild.textContent = 'Runtime tidak tersedia';
    return null;
  }
}

form.addEventListener('invalid', (event) => {
  const settings = event.target.closest('details');
  if (settings) settings.open = true;
}, true);

form.addEventListener('submit', async (event) => {
  event.preventDefault();
  const button = byId('run-experiment');
  if (button.disabled) return;
  const key = scenarioInput.value;
  const scenario = scenarios[key];
  let variants;
  try {
    variants = experimentParams(key);
  } catch (error) {
    progress.textContent = error.message;
    return;
  }
  const analyzed = byId('analyze-plan').checked;
  const runs = [[], []];
  const failures = [];
  button.disabled = true;
  attach.disabled = true;
  experimentMeter.hidden = false;
  experimentMeter.max = 2 * rounds + 2;
  experimentMeter.value = 0;
  evidenceBox.hidden = planBox.hidden = true;
  planBox.replaceChildren();
  try {
    progress.textContent = 'Mencatat ukuran katalog…';
    const before = await runtimeStatus();
    for (let round = 0; round < rounds; round++) {
      for (const i of round % 2 ? [1, 0] : [0, 1]) {
        progress.textContent = `Pengukuran ${round + 1}/${rounds} · ${scenario.labels[i]}`;
        const start = performance.now();
        try {
          const data = await request('/v1/search', variants[i], variants[i].get('mode') === 'exact' ? 310000 : 70000);
          runs[i].push({ ...data, browserMS: performance.now() - start });
        } catch (error) {
          failures.push(`Varian ${i ? 'B' : 'A'}, percobaan ${round + 1}: ${error.message}`);
        } finally {
          experimentMeter.value++;
        }
      }
    }
    latestEvidence = drawEvidence(key, variants, runs, failures);
    planBox.hidden = false;
    const planNotes = [];
    for (const [i, params] of variants.entries()) {
      const label = scenario.labels[i];
      if (!runs[i].length) {
        planBox.append(drawPlan(label, null, 'Plan dilewati karena seluruh pengukuran varian ini gagal.'));
        experimentMeter.value++;
        continue;
      }
      progress.textContent = `Mengambil ${analyzed ? 'actual' : 'estimated'} plan · ${label}`;
      const explain = new URLSearchParams(params);
      explain.set('analyze', analyzed ? '1' : '0');
      try {
        const data = await request('/v1/search/explain', explain, params.get('mode') === 'exact' ? 310000 : 70000);
        planBox.append(drawPlan(label, data));
        const indexes = [...planIndexes(data.explain.Plan)];
        planNotes.push(`- Plan ${label} (${analyzed ? 'actual' : 'estimasi'}): ${data.explain.Plan['Node Type']}. Indeks: ${indexes.join(', ') || 'tidak teridentifikasi'}.`);
      } catch (error) {
        planBox.append(drawPlan(label, null, error.message));
      } finally {
        experimentMeter.value++;
      }
    }
    const after = await runtimeStatus();
    if (latestEvidence && Number.isFinite(before?.committed_products)) {
      const state = `Katalog saat mulai: ${format(before.committed_products)} produk, ${format(before.index_bytes)} byte indeks.`;
      latestEvidence += '\n' + state;
      evidenceBox.append(element('p', state, 'evidence-note'));
      if (Number.isFinite(after?.committed_products) && before.committed_products !== after.committed_products) {
        const warning = 'Jumlah produk berubah selama eksperimen. Ulangi pada katalog stabil sebelum mengambil keputusan.';
        latestEvidence += '\n' + warning;
        evidenceBox.append(element('p', warning, 'notice'));
      }
    }
    if (latestEvidence && planNotes.length) latestEvidence += '\n' + planNotes.join('\n');
    progress.textContent = latestEvidence
      ? `${runs[0].length + runs[1].length} pengukuran sukses. Baca plan dan catat keputusan yang didukung bukti.`
      : 'Pengukuran gagal. Periksa kesiapan katalog dan layanan.';
  } finally {
    button.disabled = false;
    attach.disabled = !latestEvidence;
    experimentMeter.hidden = true;
  }
});

draft.value = [
  '# ADR — Strategi pencarian produk', '', 'Status: Diusulkan', '',
  '## Konteks dan target', '- Traffic, distribusi query/filter, skala katalog:', '- Target p95, QPS, recall/relevansi dan batas biaya:', '',
  '## Alternatif dan trade-off', '- Opsi yang dipilih serta konsekuensinya:', '- Opsi yang dipertimbangkan dan alasan ditunda:', '',
  '## Bukti dan batas pengukuran', '- Dataset, konfigurasi, cache, dan kondisi beban:', '',
  '## Pemicu evaluasi ulang', '- Ambang, metrik yang dipantau, dan tindakan:',
].join('\n');

attach.addEventListener('click', () => {
  if (!latestEvidence) return;
  draft.value = draft.value.trimEnd() + '\n\n' + latestEvidence + '\n';
  byId('adr-status').textContent = 'Bukti terakhir disisipkan ke draf.';
});

byId('copy-adr').addEventListener('click', async () => {
  try {
    await navigator.clipboard.writeText(draft.value);
    byId('adr-status').textContent = 'Markdown disalin.';
  } catch {
    draft.select();
    byId('adr-status').textContent = 'Teks dipilih. Gunakan pintasan salin di perangkatmu.';
  }
});

for (const button of document.querySelectorAll('[data-flow]')) {
  button.addEventListener('click', () => {
    if (traceController) return;
    stopReplay();
    drawFlow(button.dataset.flow, true);
  });
}
journeyMode.addEventListener('change', () => {
  stopReplay();
  traceEvents = [];
  replayIndex = 0;
  resetTraceView();
  updateReplay();
  traceMessage('Mode berubah. Jalankan trace untuk melihat hasil dari PostgreSQL.');
});
journeyForm.addEventListener('invalid', (event) => {
  const settings = event.target.closest('details');
  if (settings) settings.open = true;
}, true);
journeyForm.addEventListener('submit', (event) => {
  event.preventDefault();
  startTrace();
});
journeyPlay.addEventListener('click', () => {
  if (traceController) traceController.abort();
  else startTrace();
});
traceCursor.addEventListener('input', () => seekTrace(traceCursor.valueAsNumber));
replay.addEventListener('click', () => {
  if (replayTimer !== null) {
    stopReplay();
    traceMessage('Replay dijeda.');
    return;
  }
  if (replayIndex === 0 || replayIndex === traceEvents.length) {
    resetTraceView();
    replayIndex = 0;
  }
  traceMessage('Memutar ulang event yang sudah direkam…', 'live');
  replayStep();
});
document.addEventListener('visibilitychange', () => {
  if (document.hidden && replayTimer !== null) {
    stopReplay();
    traceMessage('Replay dijeda.');
  }
});
motion?.addEventListener('change', () => {
  if (motion.matches) movePacket();
});
const carried = new URLSearchParams(window.location.search);
for (const input of document.querySelectorAll('#experiment-form [name], #journey-form [name]')) {
  if (carried.has(input.name) && (input.name !== 'mode' || Object.hasOwn(routeDetails, carried.get('mode')))) {
    input.value = carried.get(input.name);
  }
}
scenarioInput.addEventListener('change', drawScenario);
byId('dataset-refresh').addEventListener('click', runtimeStatus);
drawFlow('api');
drawScenario();
runtimeStatus();

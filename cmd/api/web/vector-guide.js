'use strict';
(() => {
  const get = id => document.getElementById(id);
  const products = [
    {id:'A', title:'Headphone Bluetooth', price:89, vector:[1,0.45]},
    {id:'B', title:'Earbud dengan mikrofon', price:39, vector:[0.8,0.8]},
    {id:'C', title:'Headset rapat USB', price:65, vector:[0.2,1]}
  ];
  const queries = {wireless:[1,0.4], calls:[0.25,1]};
  const buttons = [...document.querySelectorAll('[data-step]')];
  let step = 0;
  let selected = products[0];
  const offline = location.protocol === 'file:' || document.documentElement.hasAttribute('data-standalone');
  const appURL = 'http://127.0.0.1:8080';
  if (offline) {
    for (const link of document.querySelectorAll('.topbar a')) {
      link.href = appURL + link.getAttribute('href');
    }
    get('katalog').classList.add('rank-offline');
    get('rank-form').hidden = true;
    get('offline-catalog').hidden = false;
    get('status').textContent = 'Geser bobot atau pilih preset untuk melihat perubahan ranking tanpa Docker.';
  }
  const boost = get('demo-boost');
  const query = get('demo-query');
  const format = new Intl.NumberFormat('id-ID',{maximumFractionDigits:3});
  const coordinates = vector => '[' + vector.map(x => format.format(x)).join(' ; ') + ']';

  function rowsForQuery() {
    const [x,y] = queries[query.value];
    const rows = products.map(product => {
      const [px,py] = product.vector;
      const similarity = (x*px + y*py) / (Math.hypot(x,y)*Math.hypot(px,py));
      return {...product, similarity};
    }).sort((a,b) => b.similarity-a.similarity);
    rows.forEach((row,i) => {
      row.initial = i+1;
      row.base = rows.length-i;
      row.bonus = boost.checked && row.price <= 50 ? 2 : 0;
    });
    if (step === 2) rows.sort((a,b) => (b.base+b.bonus)-(a.base+a.bonus) || a.initial-b.initial);
    return rows;
  }

  function drawMap() {
    const canvas = get('vector-map');
    const ctx = canvas.getContext('2d');
    if (!ctx) return;
    // Equal scale on both axes keeps vector angles meaningful at every viewport size.
    const width = Math.max(230, canvas.clientWidth || 320);
    const height = 196;
    const ratio = Math.min(window.devicePixelRatio || 1, 2);
    canvas.width = Math.round(width*ratio);
    canvas.height = Math.round(height*ratio);
    ctx.scale(ratio,ratio);
    const unit = 126;
    const origin = [Math.max(47,(width-unit)/2-17),155];
    const xy = ([x,y]) => [origin[0]+unit*x,origin[1]-unit*y];
    const line = (a,b,color,weight=1) => {
      ctx.beginPath(); ctx.moveTo(...a); ctx.lineTo(...b);
      ctx.strokeStyle = color; ctx.lineWidth = weight; ctx.stroke();
    };
    ctx.font = '12px system-ui';
    for (const tick of [0,0.5,1]) {
      line(xy([tick,0]),xy([tick,1]),'#cadbd1');
      line(xy([0,tick]),xy([1,tick]),'#cadbd1');
    }
    ctx.fillStyle='#42584d';
    ctx.fillText('Fitur panggilan ↑',origin[0]-10,16);
    ctx.fillText('0',origin[0]-13,origin[1]+5);
    ctx.fillText('1',origin[0]-13,xy([0,1])[1]+4);
    ctx.fillText('1',xy([1,0])[0]-3,origin[1]+15);
    ctx.fillText('Fitur nirkabel →',origin[0]+unit/2-30,190);
    for (const product of products) {
      const [x,y] = xy(product.vector);
      const active = step===0 && selected.id===product.id;
      line(origin,[x,y],active?'#0a6c50':'#86ac97',active?2.5:1.5);
      ctx.fillStyle=active?'#0b5d45':'#3b7158';
      ctx.beginPath();ctx.arc(x,y,4,0,2*Math.PI);ctx.fill();
      ctx.fillText(product.id,x+6,y-5);
    }
    if (step > 0) {
      const [x,y] = xy(queries[query.value]);
      ctx.setLineDash([4,3]);line(origin,[x,y],'#9a442d',2);ctx.setLineDash([]);
      ctx.fillStyle='#9a442d';ctx.fillRect(x-3,y-3,6,6);ctx.fillText('query',x+7,y+14);
    }
  }

  function render() {
    const rows = rowsForQuery();
    buttons.forEach((b,i) => {
      if (i===step) b.setAttribute('aria-current','step');
      else b.removeAttribute('aria-current');
    });
    document.querySelectorAll('[data-panel]').forEach((panel,i) => { panel.hidden = i!==step; });
    get('guide-next').textContent = ['Lanjut ke pencarian →','Lanjut ke aturan harga →',offline ? 'Uji di katalog lokal (Docker) →' : 'Uji pengaturan ini di katalog →'][step];
    const label = query.selectedOptions[0].textContent;
    get('demo-query-vector').textContent = 'Vektor ilustrasi untuk “' + label + '” = ' + coordinates(queries[query.value]) + '.';
    const headers = [
      ['Produk','Harga','Embedding'],
      ['Posisi awal','Produk','Cosine similarity'],
      ['Awal → akhir','Produk','Dasar + bonus']
    ][step];
    const tr = document.createElement('tr');
    headers.forEach(name => {
      const th = document.createElement('th'); th.scope='col'; th.textContent=name; tr.append(th);
    });
    get('demo-head').replaceChildren(tr);
    get('demo-caption').textContent = ['Tiga baris data ilustrasi','Urutan berdasarkan arah vektor','Urutan setelah aturan Go'][step];
    const body = get('demo-rows'); body.replaceChildren();
    (step===0?products:rows).forEach((row,i) => {
      const tr = body.insertRow();
      const product = row.id + ' · ' + row.title;
      if (step===0) {
        const choice = document.createElement('button');
        choice.type='button';choice.className='product-choice';choice.textContent=product;
        choice.setAttribute('aria-pressed',String(row.id===selected.id));
        choice.onclick = () => {
          selected=row;
          body.querySelectorAll('button').forEach(b => b.setAttribute('aria-pressed',String(b===choice)));
          get('demo-insight').textContent=selectionNote();drawMap();
        };
        tr.insertCell().append(choice);
        tr.insertCell().textContent='USD '+row.price;
        tr.insertCell().textContent=coordinates(row.vector);
      } else {
        const position = step===1 ? '#' + (i+1) : '#' + row.initial + ' → #' + (i+1);
        tr.insertCell().textContent=position;
        tr.insertCell().textContent=product;
        tr.insertCell().textContent=step===1 ? format.format(row.similarity) : row.base+' + '+row.bonus+' = '+(row.base+row.bonus);
      }
    });
    const top = rows[0];
    const findings = [
      selectionNote(),
      'Untuk “'+label+'”, '+top.title+' berada di posisi pertama dengan cosine similarity '+format.format(top.similarity)+'.',
      boost.checked ? 'B mendapat 2 poin karena harganya USD 39. Posisi B berubah dari #'+rows.find(r=>r.id==='B').initial+' ke #'+(rows.findIndex(r=>r.id==='B')+1)+'.' :
        'Aturan harga sedang mati. Posisi akhir setiap produk sama dengan urutan dari PostgreSQL dalam simulasi.'
    ];
    get('demo-insight').textContent=findings[step];
    drawMap();
  }
  function selectionNote() {
    return selected.title+' memiliki nilai nirkabel '+format.format(selected.vector[0])+' dan panggilan '+format.format(selected.vector[1])+'. Garis '+selected.id+' menunjukkan arah vektornya.';
  }
  function switchSource() {
    const live = location.hash === '#katalog' || (offline && location.hash !== '#simulasi');
    get('katalog').hidden=!live;get('simulasi').hidden=live;
    for (const [id,active] of [['open-guide',!live],['open-live',live]]) {
      if (active) get(id).setAttribute('aria-current','page');
      else get(id).removeAttribute('aria-current');
    }
    if (!live) render();
  }
  buttons.forEach((b,i)=>{ b.onclick=()=>{step=i;render();}; });
  query.onchange=render;boost.onchange=render;
  get('guide-next').onclick=()=>{
    if (step<2) {
      step++;
      render();
      buttons[step].focus();
      return;
    }
    if (offline) {
      const params = new URLSearchParams({demo:query.value, bonus:boost.checked?'1':'0'});
      location.href = appURL+'/ranking?'+params+'#katalog';
      return;
    }
    applyDemo();
    location.hash='katalog';
    switchSource();
    get('rank-form').elements.q.focus();
  };
  function applyDemo() {
    // Apply the demonstrated setup only through the explicit handoff.
    const form=get('rank-form');
    form.elements.q.value=query.selectedOptions[0].textContent;
    form.elements.mode.value='exact';
    form.elements.window.value='3';
    form.elements.limit.value='3';
    setColumnWeights(0, 0);
    get('rules').replaceChildren();
    if (boost.checked) {
      const rule=addRule();
      rule.querySelector('[name=max_usd]').value='50';
      rule.querySelector('[name=points]').value='2';
    }
    renumber();
    get('out').hidden=true;
    showSampleTuning();
    get('status').textContent='Contoh siap diuji dengan Exact, 3 kandidat, dan '+(boost.checked?'bonus harga +2.':'tanpa bonus harga.')+' Klik Ambil kandidat untuk membaca produk dari PostgreSQL.';
  }
  window.addEventListener('hashchange',switchSource);
  if ('ResizeObserver' in window) {
    let previousWidth=0;
    new ResizeObserver(entries=>{
      const width=entries[0].contentRect.width;
      if (width>0 && width!==previousWidth) {previousWidth=width;drawMap();}
    }).observe(get('vector-map'));
  }
  const carried = new URLSearchParams(location.search);
  if (!offline && location.hash==='#katalog' && Object.hasOwn(queries,carried.get('demo'))) {
    query.value=carried.get('demo');
    boost.checked=carried.get('bonus')==='1';
    applyDemo();
  }
  switchSource();
})();

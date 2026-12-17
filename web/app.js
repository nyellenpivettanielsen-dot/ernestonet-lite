(function () {
  'use strict';
  var $ = function (s) { return document.querySelector(s); };

  function el(tag, attrs) {
    var e = document.createElement(tag);
    attrs = attrs || {};
    Object.keys(attrs).forEach(function (k) {
      if (k === 'class') e.className = attrs[k];
      else if (k.indexOf('on') === 0) e.addEventListener(k.slice(2), attrs[k]);
      else e.setAttribute(k, attrs[k]);
    });
    for (var i = 2; i < arguments.length; i++) {
      var c = arguments[i];
      if (c === null || c === undefined) continue;
      e.appendChild(c.nodeType ? c : document.createTextNode(String(c)));
    }
    return e;
  }

  function deviceIdentity() {
    var id = localStorage.getItem('ernestonet_device_id');
    if (!id) {
      id = (window.crypto && crypto.randomUUID) ? crypto.randomUUID() :
        'dev-' + Date.now().toString(36) + '-' + Math.random().toString(36).slice(2);
      localStorage.setItem('ernestonet_device_id', id);
    }
    return id;
  }

  async function api(path, body) {
    var opt = { headers: { 'X-Requested-With': 'fetch', 'X-Device-ID': deviceIdentity() } };
    if (body !== undefined) {
      opt.method = 'POST';
      opt.headers['Content-Type'] = 'application/json';
      opt.body = JSON.stringify(body);
    }
    var r = await fetch(path, opt);
    var j = {};
    try { j = await r.json(); } catch (e) { /* sem corpo */ }
    if (!r.ok) {
      var err = new Error(j.error || ('Erro ' + r.status));
      err.status = r.status;
      throw err;
    }
    return j;
  }

  function say(text, ok) {
    var m = $('#msg');
    m.textContent = text || '';
    m.className = 'msg ' + (ok ? 'ok' : 'err');
    m.hidden = !text;
  }

  function fmt(iso) {
    var d = new Date(iso);
    if (isNaN(d) || d.getFullYear() < 2000) return null;
    return d.toLocaleString('pt-BR');
  }

  function brl(c) {
    return (c / 100).toLocaleString('pt-BR', { style: 'currency', currency: 'BRL' });
  }

  var pollTimer = null;

  async function load() {
    try {
      var me = await api('/api/me');
      showDash(me);
    } catch (e) {
      if (e.status === 401) showAuth(); else say(e.message);
    }
  }

  function showAuth() {
    $('#auth').hidden = false;
    $('#dash').hidden = true;
  }

  function showDash(me) {
    $('#auth').hidden = true;
    $('#dash').hidden = false;
    var st = $('#status');
    st.replaceChildren();
    var exp = fmt(me.expiry);
    st.appendChild(el('h2', {}, 'Olá, ' + me.name.split(' ')[0]));
    st.appendChild(el('p', {class:'hint'}, me.plan_name || ('Plano de ' + me.days + ' dias')));
    if (me.active && exp) {
      st.appendChild(el('p', {}, el('span', { class: 'pill on' }, 'Acesso ativo'), ' até ' + exp));
      var expiryMs = new Date(me.expiry).getTime();
      var countdown = el('p', { class: 'hint' }, '');
      st.appendChild(countdown);
      var progress = el('div',{class:'progress'},el('div',{class:'progress-fill'}));
      var progressFill = progress.firstChild;
      st.appendChild(progress);
      function tickExpiry() {
        var left = Math.max(0, expiryMs - Date.now());
        var totalMs = Math.max(1, Number(me.days || 30) * 86400000);
        progressFill.style.width = Math.max(0, Math.min(100, left / totalMs * 100)) + '%';
        var days = Math.floor(left / 86400000), hours = Math.floor((left % 86400000) / 3600000);
        var mins = Math.floor((left % 3600000) / 60000), secs = Math.floor((left % 60000) / 1000);
        countdown.textContent = left > 0 ? ('Tempo restante: ' + days + 'd ' + hours + 'h ' + mins + 'm ' + secs + 's') : 'Plano vencido. O acesso será bloqueado pelo servidor.';
      }
      clearInterval(window.ernestoExpiryTimer); tickExpiry();
      window.ernestoExpiryTimer = setInterval(tickExpiry, 1000);
    } else {
      clearInterval(window.ernestoExpiryTimer);
      st.appendChild(el('p', {}, el('span', { class: 'pill off' }, 'Sem acesso'), ' — pague para liberar a internet.'));
    }
    var list = $('#devs');
    list.replaceChildren();
    me.devices.forEach(function (d) {
      // Captura a identidade desta linha; nunca usa índice/posição da lista.
      var deviceMac = String(d.mac || '').toUpperCase();
      var deviceId = String(d.id || '');
      var label = d.name || 'Aparelho sem nome';
      var state = d.status === 'pending' ? ' · aguardando aprovação' : d.status === 'blocked' ? ' · bloqueado pelo administrador' : ' · autorizado';
      list.appendChild(el('div', { class: 'dev' },
        el('span', {}, el('strong', {}, label), ' ', el('code', {}, d.mac), d.current ? ' (este aparelho)' : '', el('span',{class:'hint'},state)),
        el('button', { type: 'button', class: 'sec sm', onclick: async function () {
          var name = prompt('Nome deste aparelho (' + deviceMac + '):', d.name || 'Meu aparelho');
          if (name === null) return;
          if (!deviceMac) { say('Não foi possível identificar o MAC deste aparelho. Atualize a página.'); return; }
          try { await api('/api/device/rename', { mac: deviceMac, id: deviceId, name: name }); say('Nome do aparelho atualizado.', true); load(); }
          catch (e) { say(e.message); }
        } }, 'Renomear'),
        el('button', { type: 'button', class: 'sec sm', onclick: function () { removeDev(d.mac); } }, 'Remover')));
    });
    if (!me.devices.length) list.appendChild(el('p', { class: 'hint' }, 'Nenhum aparelho cadastrado.'));
    list.appendChild(el('p', { class: 'hint' }, me.devices.filter(function(d){return !d.status || d.status === 'approved';}).length + ' autorizados; limite ' + (me.limit || 1) + ' de 3.'));
    $('#addDev').hidden = !!me.known || !me.mac;
    $('#btnPay').disabled = !me.registered;
    $('#priceLine').textContent = !me.registered
      ? (me.known ? 'Este aparelho ainda não está autorizado para pagamento e acesso. Aguarde a aprovação do administrador.' : 'Cadastre este aparelho antes de gerar o Pix.')
      : brl(me.price) + ' por ' + me.days + ' dias, em todos os seus aparelhos cadastrados.';
  }

  async function removeDev(mac) {
    if (!confirm('Remover este aparelho da sua conta?')) return;
    try { await api('/api/device/remove', { mac: mac }); say(''); load(); } catch (e) { say(e.message); }
  }

  async function pay() {
    say('');
    var btn = $('#btnPay');
    btn.disabled = true;
    try {
      var p = await api('/api/pay', {});
      var box = $('#payBox');
      box.replaceChildren();
      if (p.qr_image) box.appendChild(el('img', { src: 'data:image/png;base64,' + p.qr_image, alt: 'QR Code Pix', class: 'qr' }));
      box.appendChild(el('p', {}, 'Pix copia e cola:'));
      var ta = el('textarea', { readonly: 'readonly', rows: '4' });
      ta.value = p.qr_code;
      box.appendChild(ta);
      box.appendChild(el('p', {}, el('button', {
        type: 'button', class: 'sec', onclick: async function () {
          var copied = false;
          try {
            if (navigator.clipboard && window.isSecureContext) {
              await navigator.clipboard.writeText(ta.value);
              copied = true;
            }
          } catch (e) { /* tenta alternativa compatível */ }
          if (!copied) {
            ta.focus();
            ta.select();
            ta.setSelectionRange(0, ta.value.length);
            try { copied = document.execCommand('copy'); } catch (e) { copied = false; }
          }
          if (copied) {
            say('Código Pix copiado. Cole no aplicativo do seu banco.', true);
          } else {
            say('Não foi possível copiar automaticamente. O código está selecionado: toque e segure e escolha Copiar.', false);
          }
        }
      }, 'Copiar código')));
      if (p.window_min) box.appendChild(el('p', { class: 'hint' }, 'Liberamos ' + p.window_min + ' minutos de internet para você abrir o app do seu banco.'));
      box.appendChild(el('p', { class: 'hint' }, 'Aguardando o pagamento… esta tela atualiza sozinha.'));
      watch(p.ref);
    } catch (e) { say(e.message); }
    btn.disabled = false;
  }

  function watch(ref) {
    clearInterval(pollTimer);
    pollTimer = setInterval(async function () {
      try {
        var s = await api('/api/pay/status?ref=' + encodeURIComponent(ref));
        if (s.status === 'approved') {
          clearInterval(pollTimer);
          $('#payBox').replaceChildren();
          say('Pagamento confirmado! Sua internet está liberada.', true);
          load();
        } else if (s.status !== 'pending') {
          clearInterval(pollTimer);
          say('O pagamento não foi concluído. Gere um novo Pix. Se você pagou, fale com o administrador.');
        }
      } catch (e) { /* tenta de novo no próximo ciclo */ }
    }, 3000);
  }

  function tab(login) {
    $('#formLogin').hidden = !login;
    $('#formReg').hidden = login;
    say('');
  }

  $('#tabLogin').addEventListener('click', function () { tab(true); });
  $('#tabReg').addEventListener('click', function () { tab(false); });

  $('#formLogin').addEventListener('submit', async function (ev) {
    ev.preventDefault();
    try {
      await api('/api/login', { username: $('#lu').value, password: $('#lp').value });
      $('#lp').value = '';
      say('');
      load();
    } catch (e) { say(e.message); }
  });

  $('#formReg').addEventListener('submit', async function (ev) {
    ev.preventDefault();
    try {
      await api('/api/register', {
        name: $('#rn').value, phone: $('#rph').value, email: $('#rem').value,
        username: $('#ru').value, password: $('#rp').value
      });
      $('#rp').value = '';
      say('');
      load();
    } catch (e) { say(e.message); }
  });

  $('#btnAdd').addEventListener('click', async function () {
    var name = prompt('Como deseja identificar este aparelho?', 'Meu aparelho');
    if (name === null) return;
    try {
      var r = await api('/api/device/add', { id: deviceIdentity(), name: name });
      say(r.status === 'pending' ? 'Solicitação enviada. Aguarde a aprovação do administrador.' : 'Aparelho autorizado e cadastrado.', true);
      load();
    } catch (e) { say(e.message); }
  });
  $('#btnPay').addEventListener('click', pay);
  $('#btnDeleteAccount').addEventListener('click', async function () {
    var warning = 'Você tem certeza que deseja excluir sua conta?\\n\\nA exclusão é irreversível. Será necessário criar uma nova conta e você perderá todos os benefícios e qualquer plano que esteja ativo.';
    if (!confirm(warning)) return;
    var btn = $('#btnDeleteAccount'); btn.disabled = true;
    try {
      await api('/api/account/delete', {});
      clearInterval(pollTimer);
      clearInterval(window.ernestoExpiryTimer);
      say('Sua conta foi excluída.', true);
      showAuth();
    } catch (e) { say(e.message); btn.disabled = false; }
  });

  $('#btnOut').addEventListener('click', async function () {
    clearInterval(pollTimer);
    try { await api('/api/logout', {}); } catch (e) { /* ignora */ }
    say('');
    showAuth();
  });

  load();
})();

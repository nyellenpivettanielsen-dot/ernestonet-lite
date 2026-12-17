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

  async function api(path, body) {
    var opt = { headers: { 'X-Requested-With': 'fetch' } };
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
    if (me.active && exp) {
      st.appendChild(el('p', {}, el('span', { class: 'pill on' }, 'Acesso ativo'), ' até ' + exp));
    } else {
      st.appendChild(el('p', {}, el('span', { class: 'pill off' }, 'Sem acesso'), ' — pague para liberar a internet.'));
    }
    var list = $('#devs');
    list.replaceChildren();
    me.devices.forEach(function (d) {
      list.appendChild(el('div', { class: 'dev' },
        el('span', {}, el('code', {}, d.mac), d.current ? ' (este aparelho)' : ''),
        el('button', { type: 'button', class: 'sec sm', onclick: function () { removeDev(d.mac); } }, 'Remover')));
    });
    if (!me.devices.length) list.appendChild(el('p', { class: 'hint' }, 'Nenhum aparelho cadastrado.'));
    list.appendChild(el('p', { class: 'hint' }, me.devices.length + ' de ' + me.max + ' aparelhos.'));
    $('#addDev').hidden = me.registered || !me.mac;
    $('#priceLine').textContent = brl(me.price) + ' por ' + me.days + ' dias, em todos os seus aparelhos cadastrados.';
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
    try { await api('/api/device/add', {}); say('Aparelho cadastrado.', true); load(); } catch (e) { say(e.message); }
  });
  $('#btnPay').addEventListener('click', pay);
  $('#btnOut').addEventListener('click', async function () {
    clearInterval(pollTimer);
    try { await api('/api/logout', {}); } catch (e) { /* ignora */ }
    say('');
    showAuth();
  });

  load();
})();

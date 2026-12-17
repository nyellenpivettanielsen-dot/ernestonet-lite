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
    if (isNaN(d) || d.getFullYear() < 2000) return '—';
    return d.toLocaleString('pt-BR');
  }

  function brl(c) { return (c / 100).toLocaleString('pt-BR', { style: 'currency', currency: 'BRL' }); }

  var PROV_NAMES = { mercadopago: 'Mercado Pago (Pix)', mock: 'Teste (sem dinheiro real)' };

  var pageState = { connected: 1, accounts: 1, payments: 1 };
  var PAGE_SIZE = 25;

  function renderPaged(key, tbody, pager, items, renderRow, colspan, emptyText) {
    var totalPages = Math.max(1, Math.ceil(items.length / PAGE_SIZE));
    pageState[key] = Math.min(Math.max(1, pageState[key] || 1), totalPages);
    var start = (pageState[key] - 1) * PAGE_SIZE;
    tbody.replaceChildren();
    var visible = items.slice(start, start + PAGE_SIZE);
    if (!visible.length) {
      tbody.appendChild(el('tr', {}, el('td', { colspan: String(colspan), class: 'hint' }, emptyText)));
    } else {
      visible.forEach(function (item, index) { tbody.appendChild(renderRow(item, start + index)); });
    }
    pager.replaceChildren();
    if (items.length <= PAGE_SIZE) return;
    var info = el('span', { class: 'hint' }, 'Página ' + pageState[key] + ' de ' + totalPages + ' · ' + items.length + ' registros');
    pager.appendChild(info);
    var prev = el('button', { type: 'button', class: 'sec sm', disabled: pageState[key] === 1, onclick: function () {
      pageState[key]--; renderPaged(key, tbody, pager, items, renderRow, colspan, emptyText);
    } }, 'Anterior');
    pager.appendChild(prev);
    for (var p = 1; p <= totalPages; p++) {
      (function (number) {
        pager.appendChild(el('button', { type: 'button', class: 'sm ' + (number === pageState[key] ? '' : 'sec'), onclick: function () {
          pageState[key] = number; renderPaged(key, tbody, pager, items, renderRow, colspan, emptyText);
        } }, String(number)));
      })(p);
    }
    pager.appendChild(el('button', { type: 'button', class: 'sec sm', disabled: pageState[key] === totalPages, onclick: function () {
      pageState[key]++; renderPaged(key, tbody, pager, items, renderRow, colspan, emptyText);
    } }, 'Próxima'));
  }



  async function run(fn, okMsg) {
    try { await fn(); say(okMsg || '', !!okMsg); load(); } catch (e) { say(e.message); }
  }

  async function load() {
    var o;
    try {
      o = await api('/admin/api/overview');
    } catch (e) {
      if (e.status === 401) { $('#formLogin').hidden = false; $('#panel').hidden = true; }
      else say(e.message);
      return;
    }
    $('#formLogin').hidden = true;
    $('#panel').hidden = false;
    var isSuper = o.current_role === 'admin';
    document.querySelector('h1').textContent = isSuper ? 'ERNΞSTØNET — Administração' : 'ERNΞSTØNET — Moderador';
    var backupLink = document.querySelector('a[href="/admin/api/backup"]');
    if (backupLink) { var bb=backupLink.querySelector('button'); bb.disabled=!isSuper; bb.title=isSuper?'':'Somente o administrador principal pode fazer backup'; backupLink.style.pointerEvents=isSuper?'':'none'; backupLink.style.opacity=isSuper?'':'0.5'; backupLink.setAttribute('aria-disabled',String(!isSuper)); }
    // Indicadores visuais calculados com os dados do endpoint já existente.
    var activeCount = (o.accounts || []).filter(function (a) { return a.active && !a.blocked; }).length;
    var connectedCount = (o.connected_devices || []).filter(function (d) { return d.connected === true; }).length;
    var pendingCount = (o.payments || []).filter(function (p) { return p.status === 'pending'; }).length;
    $('#kpiClients').textContent = (o.accounts || []).length;
    $('#kpiActive').textContent = activeCount;
    $('#kpiConnected').textContent = connectedCount;
    $('#kpiPending').textContent = pendingCount;

    var sel = $('#sprov');
    if (document.activeElement !== sel) {
      sel.replaceChildren();
      o.settings.providers.forEach(function (p) {
        var opt = el('option', { value: p }, PROV_NAMES[p] || p);
        if (p === o.settings.provider) opt.selected = true;
        sel.appendChild(opt);
      });
    }
    if (document.activeElement !== $('#sprice')) $('#sprice').value = (o.settings.price / 100).toFixed(2).replace('.', ',');
    $('#tokState').textContent = o.settings.has_token ? '(configurado)' : '(NÃO configurado)';

    var connected=o.connected_devices||[], grouped={};
    connected.forEach(function(d){var k=d.username||('unknown:'+d.name);if(!grouped[k])grouped[k]={username:d.username,name:d.name,devices:[],payment_status:d.payment_status,expiry:d.expiry};grouped[k].devices.push(d);});
    var users=Object.keys(grouped).sort().map(function(k){return grouped[k];});
    $('#connectedCount').textContent='('+users.length+' usuários · '+connected.length+' aparelhos)';
    $('#connectedMsg').textContent=o.connected_error||'';
    renderPaged('connected',$('#connected'),$('#connectedPager'),users,function(u){
      var ds=el('div',{});
      u.devices.forEach(function(d){ds.appendChild(el('div',{},el('strong',{},d.device_name||'Aparelho'),' · ',el('code',{},d.mac||'—'),' · ',el('span',{class:'pill '+(d.connected?'on':'off')},d.connected?'Conectado':'Desconectado'),' · IP: ',d.ip||'—',' · Tempo: ',d.uptime||'—'));});
      var pc=u.payment_status.indexOf('Acesso ativo')===0?'on':(u.payment_status==='Vencido'||u.payment_status.indexOf('Bloqueado')>=0?'off':'');
      return el('tr',{},el('td',{},el('strong',{},u.name||'Não identificado'),el('br'),el('span',{class:'hint'},u.username||'—')),el('td',{},ds),el('td',{},el('span',{class:'pill '+pc},u.payment_status||'—')),el('td',{},fmt(u.expiry)));
    },4,'Nenhum usuário com aparelho cadastrado.');

    var connectedMACs = {};
    connected.forEach(function(d){ connectedMACs[String(d.mac||'').toUpperCase()] = true; });
    $('#count').textContent = '(' + o.accounts.length + ')';
    var tb = $('#accs');
    renderPaged('accounts', tb, $('#accountsPager'), o.accounts, function (a) {
      var devs = el('div', {});
      a.devices.forEach(function (d) {
        devs.appendChild(el('div', {}, el('strong', {}, d.name || 'Aparelho sem nome'), ' ',
          el('code', {}, d.mac), ' ', el('span',{class:'hint'},d.status==='pending'?'(aguardando aprovação)':d.status==='blocked'?'(bloqueado)':(connectedMACs[String(d.mac||'').toUpperCase()]?'(conectado)':'(desconectado)')), ' ',
          d.status !== 'pending' ? el('button', { type: 'button', class: 'sec sm', onclick: function () {
            var block = d.status !== 'blocked';
            run(function () { return api('/admin/api/device/block', { username: a.username, mac: d.mac, blocked: block }); }, block ? 'Aparelho bloqueado.' : 'Aparelho desbloqueado.');
          } }, d.status === 'blocked' ? 'Desbloquear' : 'Bloquear') : null,
          el('button', { type: 'button', class: 'sec sm', title: 'Remover aparelho', onclick: function () {
            if (confirm('Remover ' + d.mac + ' de ' + a.username + '?')) run(function () { return api('/admin/api/device/remove', { username: a.username, mac: d.mac }); });
          } }, '✕')));
      });
      if (!a.devices.length) devs.appendChild(el('span', { class: 'hint' }, '—'));
      var status = a.blocked ? el('span', { class: 'pill off' }, 'bloqueado')
        : a.active ? el('span', { class: 'pill on' }, 'ativo') : el('span', { class: 'pill' }, 'sem acesso');
      var canManage = isSuper || a.role !== 'moderator';
      var actions = el('div', { class: 'row' },
        isSuper ? el('button', { type: 'button', class: 'moderator-btn sm', onclick: function () {
          var promote=a.role!=='moderator'; if(!confirm((promote?'Promover ':'Remover função de moderador de ')+a.username+'?'))return;
          run(function(){return api('/admin/api/promote',{username:a.username,promote:promote});},promote?'Usuário promovido a moderador.':'Moderador rebaixado a cliente.');
        } },a.role==='moderator'?'Remover moderador':'Promover a moderador') : null,
        canManage ? el('button', { type: 'button', class: 'sm ' + (a.blocked ? '' : 'danger'), onclick: function () {
          run(function () { return api('/admin/api/block', { username: a.username, blocked: !a.blocked }); });
        } }, a.blocked ? 'Liberar' : 'Bloquear') : null,
        canManage ? el('button', { type: 'button', class: 'sec sm', onclick: function () {
          var d = prompt('Quantos dias de cortesia para ' + a.username + '?', '30');
          if (d === null) return;
          run(function () { return api('/admin/api/grant', { username: a.username, days: parseInt(d, 10) || 0 }); });
        } }, 'Cortesia') : null,
        canManage ? el('button', { type: 'button', class: 'sec sm', onclick: function () {
          if (confirm('Cortar o acesso de ' + a.username + ' agora?')) run(function () { return api('/admin/api/grant', { username: a.username, days: 0 }); });
        } }, 'Cortar') : null,
        canManage ? el('button', { type: 'button', class: 'sec sm', onclick: function () {
          var lim = prompt('Limite de aparelhos autorizados (1 a 3):', String(a.device_limit || 1));
          if (lim === null) return;
          run(function () { return api('/admin/api/device/limit', { username: a.username, limit: parseInt(lim,10) }); });
        } }, 'Limite') : null,
        canManage ? el('button', { type: 'button', class: 'sec sm', onclick: function () {
          var p = prompt('Nova senha para ' + a.username + ' (mínimo 8 caracteres):');
          if (!p) return;
          run(function () { return api('/admin/api/password', { username: a.username, password: p }); });
        } }, 'Senha') : null,
        canManage ? el('button', { type: 'button', class: 'danger sm', onclick: function () {
          var warning = 'Você tem certeza que deseja excluir a conta de ' + a.username + '?\\n\\nA exclusão é irreversível. O cliente precisará criar uma nova conta e perderá todos os benefícios e qualquer plano que esteja ativo.';
          if (!confirm(warning)) return;
          run(function () { return api('/admin/api/account/delete', { username: a.username }); }, 'Conta excluída.');
        } }, 'Excluir conta') : null,
        !canManage ? el('span', { class: 'hint' }, 'Somente o administrador principal') : null);
      return el('tr', {},
        el('td', {}, el('strong', {}, a.username), a.role==='moderator'?el('div',{class:'pill'},'Moderador'):null),
        el('td', {}, a.name, el('br'), el('span', { class: 'hint' }, a.phone + ' · ' + a.email)),
        el('td', {}, status, el('br'), el('span', { class: 'hint' }, 'Plano de ' + (a.plan_days || 30) + ' dias'), el('br'), el('span', { class: 'hint' }, 'até ' + fmt(a.expiry))),
        el('td', {}, devs),
        el('td', {}, actions));
    }, 5, 'Nenhum cliente cadastrado.');

    var rq = $('#requests');
    rq.replaceChildren();
    var pending = [];
    o.accounts.forEach(function(ac){ (ac.devices||[]).forEach(function(d){if(d.status==='pending')pending.push({account:ac,device:d});});});
    pending.forEach(function(x){
      rq.appendChild(el('tr',{},
        el('td',{},x.account.username),
        el('td',{},x.device.name||'Aparelho sem nome'),
        el('td',{},el('code',{},x.device.mac)),
        el('td',{},fmt(x.device.requested)),
        el('td',{},el('button',{type:'button',class:'sm',onclick:function(){run(function(){return api('/admin/api/device/decision',{username:x.account.username,mac:x.device.mac,approve:true});},'Aparelho aprovado.');}},'Aprovar e liberar vaga'),' ',
          el('button',{type:'button',class:'sec sm',onclick:function(){run(function(){return api('/admin/api/device/decision',{username:x.account.username,mac:x.device.mac,approve:false});},'Solicitação recusada.');}},'Recusar'))));
    });
    if(!pending.length)rq.appendChild(el('tr',{},el('td',{colspan:'5',class:'hint'},'Nenhuma solicitação pendente.')));
    var cb=$('#courtesy');cb.replaceChildren();
    (o.daily_courtesy||[]).forEach(function(x){
      cb.appendChild(el('tr',{},el('td',{},x.username),el('td',{},x.date),el('td',{},el('code',{},x.mac)),el('td',{},fmt(x.granted)),el('td',{},fmt(x.until))));
    });
    if(!(o.daily_courtesy||[]).length)cb.appendChild(el('tr',{},el('td',{colspan:'5',class:'hint'},'Nenhuma cortesia registrada.')));

    var pb = $('#pays');
    renderPaged('payments', pb, $('#paymentsPager'), o.payments, function (p) {
      return el('tr', {},
        el('td', {}, fmt(p.created)), el('td', {}, p.username), el('td', {}, brl(p.cents)),
        el('td', {}, PROV_NAMES[p.provider] || p.provider), el('td', {}, p.status));
    }, 5, 'Nenhum pagamento registrado.');
  }

  function priceCents() {
    var v = parseFloat($('#sprice').value.replace(/\./g, '').replace(',', '.'));
    return isNaN(v) ? 0 : Math.round(v * 100);
  }

  $('#formLogin').addEventListener('submit', async function (ev) {
    ev.preventDefault();
    try {
      await api('/admin/login', { username: $('#au').value, password: $('#ap').value });
      $('#ap').value = '';
      say('');
      load();
    } catch (e) { say(e.message); }
  });

  $('#btnSave').addEventListener('click', function () {
    run(async function () {
      await api('/admin/api/settings', { provider: $('#sprov').value, token: $('#stoken').value, price: priceCents() });
      $('#stoken').value = '';
    }, 'Salvo.');
  });

  $('#btnTest').addEventListener('click', async function () {
    try {
      var r = await api('/admin/api/test', { provider: $('#sprov').value, token: $('#stoken').value });
      say(r.message, true);
    } catch (e) { say(e.message); }
  });

  $('#btnOut').addEventListener('click', async function () {
    try { await api('/admin/logout', {}); } catch (e) { /* ignora */ }
    load();
  });

  load();
  setInterval(function () { if (!$('#panel').hidden) load(); }, 20000);
})();

// JS mínimo: alternar campos por tipo, agendamento guiado, prévia do cron, confirmação e atualização em tempo real.
document.addEventListener("DOMContentLoaded", () => {
  // Mostra só os campos do tipo de job escolhido.
  const type = document.getElementById("type");
  const syncType = () => {
    document.querySelectorAll("[data-for]").forEach(el => {
      el.hidden = !el.dataset.for.split(" ").includes(type.value);
    });
  };
  if (type) { type.addEventListener("change", syncType); syncType(); }

  // Novo job: cada servidor tem os próprios containers.
  document.getElementById("server")?.addEventListener("change", e => {
    location.assign("/jobs/new" + (e.target.value ? "?servidor=" + encodeURIComponent(e.target.value) : ""));
  });

  // Novo job: escolher um container preenche tipo, nome e campos.
  const source = document.getElementById("source_container");
  const field = n => document.querySelector(`[name="${n}"]`);
  const labels = { volume: "Volumes Docker", postgres: "PostgreSQL", mysql: "MySQL/MariaDB", mongo: "MongoDB" };
  const hint = () => {
    const o = source.selectedOptions[0] || {}, d = o.dataset || {}, out = [];
    if (!source.disabled && !o.value) out.push("Selecione um container para liberar os demais campos.");
    if (o.value) {
      if (d.kind === "volume") {
        if (!d.volumes) out.push("Este container não tem volumes nomeados: não há o que copiar num job de volumes.");
      } else {
        out.push(`Tipo detectado pela imagem: ${labels[d.kind]} (dump). Para copiar os arquivos do volume, troque o Tipo.`);
        if (d.running !== "true") out.push("O container está parado: o dump só funciona com ele ligado.");
      }
      if (d.binds) out.push(`Pastas do host (bind mounts) não entram no backup: ${d.binds}.`);
    }
    document.getElementById("container-hint").textContent = out.join(" ");
  };
  // Enquanto nenhum container for escolhido, o resto do formulário fica bloqueado.
  // (Se o Docker não respondeu, o select vem desabilitado e o formulário fica livre.)
  const lock = () => {
    const locked = !source.disabled && !source.value;
    document.querySelectorAll("[data-lock]").forEach(f => { f.disabled = locked; });
    document.querySelectorAll("[data-save]").forEach(b => { b.disabled = locked; });
    document.getElementById("job-form").classList.toggle("locked", locked);
    return locked;
  };
  const fill = () => {
    const o = source.selectedOptions[0], d = o.dataset;
    if (lock()) return hint();
    type.value = d.kind; syncType();
    const name = field("name");
    if (!name.value || name.dataset.auto === "1") {
      name.value = (d.kind === "volume" ? "Volumes " : "Dump ") + o.value;
      name.dataset.auto = "1";
    }
    if (d.kind === "volume") {
      field("volumes").value = d.volumes;
    } else {
      field("container").value = o.value;
      field("db_user").value = d.dbuser;
    }
    hint();
  };
  if (source && type) {
    source.addEventListener("change", fill);
    field("name").addEventListener("input", e => { e.target.dataset.auto = "0"; });
    const picker = containerPicker(source, labels);
    lock();
    hint();

    // "Atualizar containers": relista sem recarregar a página (o que foi digitado não se perde).
    const refresh = document.getElementById("refresh-containers");
    const status = document.getElementById("containers-status");
    const option = c => {
      const o = new Option(`${c.name} — ${c.image_short}`, c.name);
      Object.assign(o.dataset, { kind: c.kind, image: c.image_short, volumes: (c.volumes || []).join(", "),
        binds: (c.binds || []).join(", "), dbuser: c.db_user || "", running: String(c.running) });
      return o;
    };
    const group = (label, list) => {
      const g = document.createElement("optgroup");
      g.label = label;
      g.append(...list.map(option));
      return g;
    };
    refresh?.addEventListener("click", async () => {
      const label = refresh.textContent;
      refresh.disabled = true;
      refresh.textContent = "Atualizando…";
      try {
        const res = await fetch("/api/containers?servidor=" + encodeURIComponent(field("server")?.value || ""), { cache: "no-store" });
        const data = await res.json();
        if (data.error) throw new Error(data.error);
        const prev = source.value;
        const placeholder = source.options[0];
        const on = data.containers.filter(c => c.running), off = data.containers.filter(c => !c.running);
        source.replaceChildren(placeholder, group("Ligados", on), group("Parados", off));
        source.disabled = data.containers.length === 0;
        const kept = data.containers.some(c => c.name === prev);
        if (kept) source.value = prev; else placeholder.selected = true;
        const hora = new Date().toLocaleTimeString("pt-BR");
        status.textContent = `Lista atualizada às ${hora}: ${data.containers.length} containers (${on.length} ligados).` +
          (prev && !kept ? ` O container "${prev}" não existe mais; selecione outro.` : "");
      } catch (e) {
        status.textContent = "Não foi possível atualizar a lista: " + e.message;
      } finally {
        refresh.disabled = false;
        refresh.textContent = label;
        picker.update();
        lock();
        hint();
      }
    });
  }

  // Prévia: frase em português da expressão cron (e o erro, se for inválida).
  const cron = document.getElementById("cron_expr");
  const preview = document.getElementById("cron-preview");
  const desc = document.getElementById("cron-desc");
  let timer;
  const updatePreview = () => {
    clearTimeout(timer);
    timer = setTimeout(async () => {
      const res = await fetch("/api/cron-preview?expr=" + encodeURIComponent(cron.value));
      const data = await res.json();
      if (desc) desc.textContent = data.error ? "" : data.desc;
      // Só a frase fica visível; a lista de datas não é mostrada, apenas o erro, se houver.
      preview.hidden = !data.error;
      preview.textContent = data.error ? "Agendamento inválido: " + data.error : "";
    }, 250);
  };
  if (cron && preview) cron.addEventListener("input", updatePreview);

  // Agendamento guiado: monta a expressão cron a partir de escolhas simples.
  // Os padrões são os mesmos de scheduler.Describe (Go).
  const sched = document.getElementById("sched");
  if (sched && cron) {
    const $ = id => document.getElementById(id);
    const time = $("s_time"), dom = $("s_dom"), every = $("s_every"), err = $("sched-err"), raw = $("cron-raw");
    const modes = [...document.querySelectorAll('[name="s_mode"]')];
    const days = [...document.querySelectorAll('[name="s_day"]')];
    for (let d = 1; d <= 28; d++) dom.add(new Option("Dia " + d, d));
    const pad = n => String(n).padStart(2, "0");
    const mode = () => (modes.find(m => m.checked) || {}).value;
    const setMode = v => modes.forEach(m => { m.checked = m.value === v; });

    // Lê a expressão atual (edição de um job) e posiciona os controles; o que não reconhece vira "Avançado".
    const parse = () => {
      const e = cron.value.trim().replace(/\s+/g, " ");
      let m;
      const setTime = (h, mi) => { time.value = pad(h) + ":" + pad(mi); };
      const okTime = (h, mi) => +h < 24 && +mi < 60;
      if (e === "") { setTime(2, 0); return setMode("daily"); }
      if ((m = e.match(/^(\d{1,2}) (\d{1,2}) \* \* \*$/)) && okTime(m[2], m[1])) { setTime(m[2], m[1]); return setMode("daily"); }
      if ((m = e.match(/^(\d{1,2}) (\d{1,2}) \* \* ([0-6](?:,[0-6])*)$/)) && okTime(m[2], m[1])) {
        setTime(m[2], m[1]);
        const sel = m[3].split(",");
        days.forEach(d => { d.checked = sel.includes(d.value); });
        return setMode("weekly");
      }
      if ((m = e.match(/^0 \*(?:\/(\d{1,2}))? \* \* \*$/)) && [...every.options].some(o => o.value === (m[1] || "1"))) {
        every.value = m[1] || "1";
        return setMode("hours");
      }
      if ((m = e.match(/^(\d{1,2}) (\d{1,2}) (\d{1,2}) \* \*$/)) && okTime(m[2], m[1]) && +m[3] >= 1 && +m[3] <= 28) {
        setTime(m[2], m[1]); dom.value = +m[3];
        return setMode("monthly");
      }
      setMode("custom");
    };

    const build = () => {
      const [h, mi] = (time.value || "02:00").split(":").map(Number);
      switch (mode()) {
        case "daily": return `${mi} ${h} * * *`;
        case "weekly": {
          const sel = days.filter(d => d.checked).map(d => d.value).sort();
          return sel.length ? `${mi} ${h} * * ${sel.join(",")}` : null;
        }
        case "hours": return every.value === "1" ? "0 * * * *" : `0 */${every.value} * * *`;
        case "monthly": return `${mi} ${h} ${dom.value} * *`;
      }
      return cron.value; // avançado: vale o que foi digitado
    };

    const apply = () => {
      const m = mode();
      document.querySelectorAll("[data-smode]").forEach(el => {
        el.hidden = !el.dataset.smode.split(" ").includes(m);
      });
      raw.hidden = m !== "custom";
      const c = build();
      err.hidden = c !== null;
      err.textContent = c === null ? "Escolha pelo menos um dia da semana." : "";
      if (c !== null) cron.value = c;
      updatePreview();
    };

    sched.hidden = false;
    parse();
    apply();
    [...modes, ...days, time, dom, every].forEach(el => el.addEventListener("change", apply));
    time.addEventListener("input", apply);
    document.querySelectorAll("[data-days]").forEach(b => b.addEventListener("click", () => {
      const sel = b.dataset.days.split(",");
      days.forEach(d => { d.checked = sel.includes(d.value); });
      apply();
    }));
    document.querySelectorAll("[data-time]").forEach(b => b.addEventListener("click", () => {
      time.value = b.dataset.time;
      apply();
    }));
    cron.form.addEventListener("submit", e => {
      if (build() === null) { e.preventDefault(); err.hidden = false; err.scrollIntoView({ block: "center" }); }
    });
  }

  document.querySelectorAll("[data-keep]").forEach(b => b.addEventListener("click", () => {
    field("keep_days").value = b.dataset.keep;
    field("keep_days").dispatchEvent(new Event("input", { bubbles: true }));
  }));

  // Resumo do job: o que vai acontecer, em português, e o que faria o backup falhar.
  const summary = document.getElementById("job-summary");
  if (summary && type) {
    const put = (id, text) => { document.getElementById(id).textContent = text || "Falta escolher"; };
    // Cada backup de volume é completo: mostra quanto a conta vai guardar.
    const sizes = {};
    const bytes = s => { const m = /([\d.]+)\s*([kMGTP]?)/.exec(s || ""); return m ? m[1] * 1000 ** " kMGTP".indexOf(m[2] || " ") : 0; };
    const human = n => { let i = 0; while (n >= 1000 && i < 5) { n /= 1000; i++; } return (n < 10 && i ? n.toFixed(1).replace(".", ",") : Math.round(n)) + " " + ["B", "kB", "MB", "GB", "TB", "PB"][i]; };
    const perDay = expr => { // quantas vezes por dia a expressão cron roda, em média
      const f = expr.trim().split(/\s+/);
      if (f.length !== 5) return 1;
      const count = (s, total) => s.split(",").reduce((sum, p) => {
        const [range, step] = p.split("/"), [a, b] = range.split("-");
        return sum + Math.ceil((range === "*" ? total : b ? b - a + 1 : step ? total - a : 1) / (step || 1));
      }, 0);
      return count(f[0], 60) * count(f[1], 24) * (f[2] === "*" ? 1 : count(f[2], 31) / 30.4) * (f[4] === "*" ? 1 : count(f[4], 7) / 7);
    };
    const space = async (container, volumes, days) => {
      const row = document.getElementById("sum-space-row");
      row.hidden = true;
      if (!container || !volumes || !(days > 0)) return;
      const url = `/containers/${encodeURIComponent(container)}/usage?servidor=${encodeURIComponent(field("server")?.value || "")}`;
      if (sizes[url] === undefined) {
        sizes[url] = null; // buscando
        try { sizes[url] = (await (await fetch(url)).json()).volumes || {}; } catch { sizes[url] = {}; }
        return update();
      }
      const one = volumes.split(",").reduce((n, v) => n + bytes(sizes[url]?.[v.trim()]), 0);
      if (!one) return;
      const copies = Math.max(1, Math.ceil(perDay(field("cron_expr").value) * days));
      put("sum-space", `Até ${human(one * copies)}: ${copies === 1 ? "1 cópia" : copies + " cópias"} de ${human(one)}, antes de compactar`);
      row.hidden = false;
    };
    const update = () => {
      const src = source?.selectedOptions[0], dst = field("destination_id")?.selectedOptions[0];
      const chosen = !source || source.disabled || source.value;
      const volume = type.value === "volume", days = +field("keep_days").value;
      const what = volume ? field("volumes").value : field("container").value;
      put("sum-what", chosen && what && (volume ? "Volumes: " + what
        : `${labels[type.value]} do container ${what}, ` + (field("db_name").value ? "banco " + field("db_name").value : "todos os bancos")));
      put("sum-where", dst?.dataset.name);
      put("sum-when", field("enabled").checked ? desc.textContent : "Só quando você pedir (agendamento desligado)");
      put("sum-keep", days > 0 && (days === 1 ? "1 dia" : days + " dias"));
      space(volume && chosen ? source?.value : "", what, days);
      const warn = [];
      if (!volume && src?.value && src.value === what && src.dataset.running !== "true") warn.push(`O container ${what} está parado. Ligue-o antes do backup.`);
      if (volume && chosen && !what) warn.push("Este container não tem volumes para copiar.");
      if (dst && dst.dataset.ready !== "true") warn.push(`A conexão ${dst.dataset.name} ainda não está ligada ao Google. Ao salvar, você vai direto para esse passo.`);
      document.getElementById("sum-warn").replaceChildren(...warn.map(t => Object.assign(document.createElement("li"), { textContent: t })));
    };
    summary.hidden = false;
    type.form.addEventListener("input", update);
    type.form.addEventListener("change", update);
    type.form.addEventListener("click", () => setTimeout(update)); // atalhos de dias, horário e retenção
    new MutationObserver(update).observe(desc, { childList: true, characterData: true, subtree: true });
    update();
  }

  // Leva ao primeiro campo com erro.
  document.querySelector(".form .field-err:not([hidden]):not(:empty)")?.scrollIntoView({ block: "center" });

  // Destino: mostra só os campos do tipo escolhido (S3, R2, Google Drive).
  const kindRadios = [...document.querySelectorAll('#dest-form [name="kind"]')];
  const kindFixed = document.getElementById("dest-kind-fixed");
  const syncKind = () => {
    const k = kindFixed ? kindFixed.value : (kindRadios.find(r => r.checked) || {}).value;
    document.querySelectorAll("[data-dkind]").forEach(el => {
      el.hidden = el.dataset.dkind !== k;
      el.querySelectorAll("input").forEach(i => { i.disabled = el.hidden; }); // não envia campos de outro tipo
    });
  };
  if (kindRadios.length || kindFixed) { kindRadios.forEach(r => r.addEventListener("change", syncKind)); syncKind(); }

  // Toggle "conexão padrão": vale na hora, sem perder o que está sendo editado.
  document.querySelectorAll("[data-default-url]").forEach(t => t.addEventListener("change", async () => {
    t.disabled = true; // a padrão não se desliga: ativa-se outra
    let ok = false;
    try { ok = (await fetch(t.dataset.defaultUrl, { method: "POST", headers: { "X-Live": "1" } })).status === 204; } catch { /* sem conexão */ }
    if (!ok) { t.checked = false; t.disabled = false; }
  }));

  // Assistente de conexão: um passo por vez. Sem JS, todos os passos aparecem em sequência.
  const wizard = document.getElementById("wizard");
  if (wizard) {
    const form = document.getElementById("dest-form"), isNew = wizard.dataset.new === "true";
    const el = id => document.getElementById(id);
    const prev = el("wiz-prev"), next = el("wiz-next"), save = el("wiz-save"), dirtyMsg = el("wiz-dirty");
    const rail = () => [...wizard.querySelectorAll("[data-rail]")].filter(li => !li.hidden);
    const keys = () => rail().map(li => li.dataset.rail);
    const panel = k => el("passo-" + k);
    const inForm = k => form.contains(panel(k));
    const DRAFT = "conexao-rascunho", kept = ["name", "path"]; // nunca guarda credenciais nem senhas
    let current = wizard.dataset.start, reached = 0, dirty = false;
    form.noValidate = true; // a checagem é por passo: o navegador não focaria um campo escondido
    form.querySelectorAll("[data-need]").forEach(i => { i.required = true; });

    const invalid = k => inForm(k) && [...panel(k).querySelectorAll("input")].find(i => !i.checkValidity());
    const draft = () => {
      if (!isNew) return;
      const d = { step: current, reached, kind: form.elements.kind.value };
      kept.forEach(n => { d[n] = form.elements[n].value; });
      sessionStorage.setItem(DRAFT, JSON.stringify(d));
    };
    const show = (k, focus) => {
      const all = keys(), i = all.indexOf(k);
      if (i < 0) return;
      current = k;
      reached = Math.max(reached, i);
      wizard.querySelectorAll(".wiz-panel").forEach(p => p.classList.toggle("is-active", p.dataset.step === k));
      rail().forEach((li, n) => {
        const done = isNew ? n < reached && n !== i : li.dataset.done !== undefined;
        li.className = n === i ? "is-current" : done ? "is-done" : "";
        const a = li.firstElementChild;
        n === i ? a.setAttribute("aria-current", "step") : a.removeAttribute("aria-current");
        isNew && n > reached ? a.setAttribute("aria-disabled", "true") : a.removeAttribute("aria-disabled");
      });
      el("wiz-count").textContent = `Passo ${i + 1} de ${all.length}`;
      const last = !all[i + 1] || !inForm(k) || (isNew && !panel(all[i + 1])); // o resto só existe depois de salvar
      const manual = panel(k).dataset.fields === undefined;
      prev.hidden = i === 0;
      next.hidden = last;
      next.textContent = isNew && manual ? "Já fiz, continuar" : "Continuar";
      save.hidden = isNew ? !last : manual;
      dirtyMsg.hidden = true;
      if (focus) {
        if (wizard.getBoundingClientRect().top < 0) wizard.scrollIntoView();
        panel(k).querySelector("h2").focus({ preventScroll: true });
      }
      draft();
    };
    const go = k => {
      const all = keys(), from = all.indexOf(current), to = all.indexOf(k);
      if (isNew && to > from) { // não pula passo incompleto
        const bad = all.slice(from, to).find(x => panel(x) && invalid(x));
        if (bad) { show(bad); invalid(bad).reportValidity(); return; }
        if (!panel(k)) return;
      }
      if (!isNew && dirty && !inForm(k)) { dirtyMsg.hidden = false; return; } // testaria a configuração antiga
      show(k, true);
    };
    const step = n => go(keys()[keys().indexOf(current) + n]);
    prev.addEventListener("click", () => step(-1));
    next.addEventListener("click", () => step(1));
    wizard.querySelector(".rail").addEventListener("click", e => {
      const a = e.target.closest("a");
      if (!a) return;
      e.preventDefault();
      if (a.getAttribute("aria-disabled") !== "true") go(a.parentElement.dataset.rail);
    });
    form.addEventListener("input", () => { dirty = true; draft(); });
    kindRadios.forEach(r => r.addEventListener("change", () => { reached = 0; show("conta"); }));
    form.addEventListener("submit", e => {
      if (isNew && !next.hidden) { e.preventDefault(); step(1); return; } // Enter no meio do caminho avança
      const bad = keys().find(k => panel(k) && invalid(k));
      if (bad) { e.preventDefault(); show(bad); invalid(bad).reportValidity(); }
    });

    // Recarregar a página (ou voltar do Google Cloud) retoma do mesmo passo.
    if (isNew && wizard.dataset.errors === undefined) {
      let d = null;
      try { d = JSON.parse(sessionStorage.getItem(DRAFT)); } catch { /* rascunho ilegível: começa do zero */ }
      if (d) {
        const r = kindRadios.find(x => x.value === d.kind);
        if (r) { r.checked = true; syncKind(); }
        kept.forEach(n => { if (d[n]) form.elements[n].value = d[n]; });
        const all = keys(), at = all.indexOf(d.step);
        // Credenciais não são guardadas: volta ao primeiro passo que ficou incompleto.
        const k = all.slice(0, Math.max(at, 0)).find(x => panel(x) && invalid(x)) || (at > 0 && panel(d.step) ? d.step : "conta");
        reached = all.indexOf(k);
        current = k;
      }
    }
    if (!isNew) sessionStorage.removeItem(DRAFT);
    show(current);
  }

  // Botões "Copiar" (URI de redirecionamento, comandos).
  // (Delegado ao documento: vale também para o que é carregado depois, como o modal.)
  document.addEventListener("click", async ev => {
    const b = ev.target.closest("[data-copy], [data-copy-text], [data-copy-near]");
    if (!b) return;
    const el = b.dataset.copyNear !== undefined ? b.previousElementSibling : document.getElementById(b.dataset.copy);
    const text = b.dataset.copyText ?? (el.value !== undefined ? el.value : el.textContent);
    try { await navigator.clipboard.writeText(text); } catch {
      // Em http://IP o navegador não oferece a área de transferência: copia por um campo
      // temporário, dentro do modal se for o caso (fora dele nada recebe foco).
      const t = document.createElement("textarea");
      t.value = text;
      t.className = "sr-only";
      b.parentNode.append(t);
      t.select();
      const ok = document.execCommand("copy");
      t.remove();
      b.focus();
      if (!ok) return;
    }
    if (b.dataset.copyText !== undefined) { // botão só de ícone
      b.classList.add("copied");
      setTimeout(() => b.classList.remove("copied"), 1500);
      return;
    }
    if (b.textContent === "Copiado") return;
    const old = b.textContent;
    b.textContent = "Copiado";
    setTimeout(() => { b.textContent = old; }, 1500);
  });

  // Baixar um backup: buscar os dados na conta demora. O servidor devolve o código
  // t num cookie quando o arquivo começa a chegar, e aí o botão volta ao normal.
  document.addEventListener("click", ev => {
    const a = ev.target.closest("[data-download]");
    if (!a || ev.metaKey || ev.ctrlKey) return;
    ev.preventDefault();
    if (a.getAttribute("aria-disabled")) return;
    const token = Date.now().toString(36), label = a.getAttribute("aria-label"), since = Date.now();
    a.setAttribute("aria-disabled", "true");
    a.setAttribute("aria-label", "Preparando o download"); // na tela, um indicador girando (app.css)
    location.href = a.getAttribute("href") + "?t=" + token;
    const wait = setInterval(() => {
      if (!document.cookie.includes("bk_download=" + token) && Date.now() - since < 5 * 60000) return;
      clearInterval(wait);
      a.removeAttribute("aria-disabled");
      a.setAttribute("aria-label", label);
    }, 400);
  });

  // Ações demoradas: desabilita o botão e avisa que está trabalhando.
  document.querySelectorAll("form[data-busy]").forEach(f => f.addEventListener("submit", () => {
    const b = f.querySelector("button");
    if (b) { b.disabled = true; b.textContent = f.dataset.busy; }
  }));

  // Confirmação antes de ações destrutivas, num modal do próprio app.
  // No documento, e não em cada formulário: os trechos ao vivo são trocados o tempo todo.
  const confirmBox = document.getElementById("confirm");
  let asking = null;
  document.addEventListener("submit", e => {
    const { confirm: title, confirmText, confirmYes } = e.target.dataset;
    if (!title) return;
    e.preventDefault();
    asking = e.target;
    document.getElementById("confirm-title").textContent = title;
    document.getElementById("confirm-text").textContent = confirmText;
    confirmBox.querySelector("[data-yes]").textContent = confirmYes;
    confirmBox.showModal();
  });
  confirmBox?.addEventListener("click", e => {
    if (e.target.closest("[data-yes]") && asking) {
      // A atualização ao vivo pode ter trocado o formulário com o modal aberto,
      // e um formulário fora da página não é enviado.
      if (!asking.isConnected) { asking.hidden = true; document.body.append(asking); }
      asking.submit();
      confirmBox.close();
    } else if (e.target === confirmBox || e.target.closest("[data-no]")) confirmBox.close();
  });
  confirmBox?.addEventListener("close", () => { asking = null; });

  // Filtro do histórico envia ao trocar.
  document.querySelectorAll("[data-autosubmit]").forEach(el =>
    el.addEventListener("change", () => el.form.submit()));

  // Containers: busca e filtros. A lista é trocada ao vivo, por isso tudo é refeito a cada atualização.
  const tools = document.getElementById("c-tools");
  if (tools) {
    const search = document.getElementById("c-search"), none = document.getElementById("c-none");
    const plain = t => t.toLowerCase().normalize("NFD").replace(/[\u0300-\u036f]/g, "");
    let filtering = false;
    const apply = () => {
      const q = plain(search.value.trim()), f = tools.querySelector(":checked").value;
      const rows = [...document.querySelectorAll(".c-row")];
      const has = (r, tag) => !tag || r.dataset.tags.split(" ").includes(tag);
      const found = rows.filter(r => plain(r.dataset.text).includes(q));
      tools.querySelectorAll("[data-count]").forEach(c => { c.textContent = found.filter(r => has(r, c.dataset.count)).length; });
      rows.forEach(r => { r.hidden = !found.includes(r) || !has(r, f); });
      const now = !!(q || f);
      document.querySelectorAll(".c-group").forEach(g => {
        g.hidden = !g.querySelector(".c-row:not([hidden])");
        // Filtrando, abre os grupos para mostrar o resultado; ao limpar, volta ao padrão.
        if (now !== filtering) g.open = now || g.dataset.defaultOpen !== undefined;
      });
      filtering = now;
      none.hidden = !rows.length || rows.some(r => !r.hidden);
    };
    tools.hidden = false;
    tools.addEventListener("input", apply);
    document.addEventListener("live:refresh", apply);
    apply();
  }

  // Detalhes do container: abre a página dele num modal. Consumo e tamanhos
  // chegam depois, porque o Docker leva alguns segundos para calcular.
  const usage = async root => {
    const box = root.querySelector("[data-usage-url]");
    if (!box) return;
    let u = {};
    try {
      const res = await fetch(box.dataset.usageUrl, { cache: "no-store" });
      if (res.ok) u = await res.json();
    } catch { /* mostra "indisponível" */ }
    const put = (el, v) => { el.textContent = v || "indisponível"; };
    box.querySelectorAll("[data-usage]").forEach(el => put(el, u[el.dataset.usage]));
    box.querySelectorAll("[data-volume]").forEach(el => put(el, u.volumes?.[el.dataset.volume]));
  };
  usage(document);
  const modal = document.getElementById("modal");
  if (modal) {
    const body = document.getElementById("modal-body");
    let current = 0;
    document.addEventListener("click", async e => {
      const link = e.target.closest("[data-modal]");
      if (!link || e.metaKey || e.ctrlKey || e.shiftKey) return; // nova aba continua funcionando
      e.preventDefault();
      const id = ++current;
      const message = t => body.replaceChildren(Object.assign(document.createElement("p"), { className: "muted", textContent: t }));
      message("Carregando…");
      modal.showModal();
      try {
        const res = await fetch(link.href, { headers: { "X-Live": "1" }, cache: "no-store" });
        if (res.redirected && new URL(res.url).pathname === "/login") { location.href = "/login"; return; }
        const detail = new DOMParser().parseFromString(await res.text(), "text/html").querySelector("#c-detail, [data-modal-content]");
        if (id !== current) return;
        if (!detail) return message("Este item não existe mais. Feche e confira a lista atualizada.");
        body.replaceChildren(detail);
        modal.scrollTop = 0;
        body.querySelector("[autofocus]")?.focus();
        usage(body);
      } catch { if (id === current) message("O painel não respondeu. Feche e tente de novo."); }
    });
    // Fecha no X ou clicando fora (o Esc é nativo do <dialog>).
    modal.addEventListener("click", e => {
      const close = e.target.closest("[data-close]");
      if (!close && body.querySelector("[data-keep]")) return; // conteúdo mostrado uma vez só: não some num clique fora
      if (close) e.preventDefault(); // "Cancelar" é um link para quando a tela abre fora do modal
      if (close || e.target === modal) modal.close();
    });
    modal.addEventListener("close", () => {
      if (body.querySelector("[data-keep]")) location.reload(); // a página por trás mudou
      current++;
      body.replaceChildren();
    });
    // Formulário que mostra o próprio erro sem sair do modal. Deu certo: o servidor
    // redireciona, e a página recarrega com o aviso.
    modal.addEventListener("submit", async e => {
      const form = e.target;
      if (form.dataset.inline === undefined) return;
      e.preventDefault();
      const button = form.querySelector("button"), id = current;
      button.disabled = true;
      try {
        const res = await fetch(form.action, { method: "POST", body: new URLSearchParams(new FormData(form)), redirect: "manual" });
        if (res.type === "opaqueredirect") { location.href = "/profile"; return; }
        const next = new DOMParser().parseFromString(await res.text(), "text/html").querySelector("[data-modal-content]");
        if (!next) throw new Error("resposta inesperada");
        if (id !== current) return;
        body.replaceChildren(next);
        next.querySelector("[autofocus]")?.focus();
      } catch {
        button.disabled = false;
        const box = form.querySelector(".alert") ?? Object.assign(document.createElement("div"), { className: "alert err" });
        box.setAttribute("role", "alert");
        box.textContent = "O painel não respondeu. Tente de novo.";
        form.querySelector("label").before(box);
      }
    });
  }

  // Menu do perfil: fecha ao clicar fora ou com Esc (abrir e fechar é nativo do <details>).
  const menu = document.getElementById("user-menu");
  if (menu) {
    document.addEventListener("click", e => { if (!menu.contains(e.target)) menu.open = false; });
    document.addEventListener("keydown", e => {
      if (e.key === "Escape" && menu.open) { menu.open = false; menu.querySelector("summary").focus(); }
    });
    // Tema: aplica na hora e guarda num cookie, que o servidor lê na próxima página.
    menu.querySelectorAll('[name="theme"]').forEach(i => i.addEventListener("change", () => {
      if (i.value) document.documentElement.dataset.theme = i.value;
      else delete document.documentElement.dataset.theme;
      document.cookie = `theme=${i.value}; path=/; max-age=${i.value ? 31536000 : 0}; samesite=lax`;
    }));
  }

  // Mensagens do Telegram: prévia ao digitar e variáveis que entram onde está o cursor.
  const messages = document.getElementById("tg-messages");
  if (messages) {
    const areas = [...messages.querySelectorAll("textarea")];
    let last = areas[0];
    const preview = a => {
      const sample = JSON.parse(a.dataset.sample);
      a.closest(".tg-msg").querySelector("[data-preview]").textContent =
        a.value.replace(/\{\{\s*([^{}]*?)\s*\}\}/g, (m, k) => Object.hasOwn(sample, k) ? sample[k] : m);
    };
    areas.forEach(a => {
      const restore = a.parentElement.querySelector("[data-restore]");
      const changed = () => { preview(a); restore.hidden = a.value === a.dataset.default; };
      a.addEventListener("focus", () => { last = a; });
      a.addEventListener("input", changed);
      restore.addEventListener("click", () => { a.value = a.dataset.default; changed(); a.focus(); });
      changed();
    });
    messages.querySelectorAll("[data-var]").forEach(b => b.addEventListener("click", () => {
      last.setRangeText("{{" + b.dataset.var + "}}", last.selectionStart, last.selectionEnd, "end");
      last.focus();
      last.dispatchEvent(new Event("input", { bubbles: true }));
    }));
  }

  document.querySelectorAll("select:not(#source_container)").forEach(selectMenu);

  live();
});

// Tempo real: o WebSocket avisa o que mudou; a página então busca a si mesma e
// troca só os trechos [data-live] cujo tipo de evento interessa. Formulários
// não são trechos vivos, então nada do que se digita é perdido.
function live() {
  const badge = document.getElementById("live");
  if (!badge) return; // tela de login
  const regions = () => [...document.querySelectorAll("[data-live]")];
  const paint = () => {
    // CSP bloqueia style inline, então a largura da barra é aplicada via JS.
    document.querySelectorAll("[data-progress]").forEach(el => { el.style.width = el.dataset.progress; });
  };
  const elapsed = () => document.querySelectorAll("[data-elapsed]").forEach(el => {
    const s = Math.max(0, Math.floor(Date.now() / 1000 - el.dataset.elapsed));
    const h = Math.floor(s / 3600), m = Math.floor(s / 60) % 60;
    el.textContent = h ? `${h}h${m}m` : m ? `${m}m${s % 60}s` : `${s}s`;
  });

  const swap = (old, next) => {
    if (old.dataset.append !== undefined) { // log: só acrescenta, preservando rolagem e seleção
      const bottom = old.scrollHeight - old.scrollTop - old.clientHeight < 40;
      const lines = [...next.children].slice(old.children.length);
      lines.forEach(l => old.append(l, "\n"));
      if (bottom && lines.length) old.scrollTop = old.scrollHeight;
      return;
    }
    // Mantém o que é estado da tela: detalhes abertos e a largura atual da barra.
    const open = [...old.querySelectorAll("details")];
    next.querySelectorAll("details").forEach((d, i) => {
      const was = d.dataset.key === undefined ? open[i] : open.find(o => o.dataset.key === d.dataset.key);
      if (was) d.open = was.open;
    });
    const bars = [...old.querySelectorAll("[data-progress]")];
    next.querySelectorAll("[data-progress]").forEach((b, i) => { if (bars[i]) b.style.width = bars[i].style.width; });
    if (old.isEqualNode(next)) return;
    const focusable = el => [...el.querySelectorAll("a, button")];
    const focus = focusable(old).indexOf(document.activeElement);
    old.replaceWith(next);
    if (focus >= 0) focusable(next)[focus]?.focus({ preventScroll: true });
  };

  let busy = null, again = false, timer;
  // Devolve se deu certo. Com uma atualização em curso, espera por ela.
  const refresh = () => {
    if (busy) { again = true; return busy; }
    return busy = reload();
  };
  const reload = async () => {
    if (!regions().length) { busy = null; return false; }
    try {
      const res = await fetch(location.pathname + location.search, { headers: { "X-Live": "1" }, cache: "no-store" });
      if (res.redirected && new URL(res.url).pathname === "/login") { location.href = "/login"; return; }
      if (!res.ok) return false;
      const doc = new DOMParser().parseFromString(await res.text(), "text/html");
      const fresh = [...doc.querySelectorAll("[data-live]")];
      regions().forEach((el, i) => { if (fresh[i]) swap(el, fresh[i]); });
      paint();
      elapsed();
      document.dispatchEvent(new Event("live:refresh"));
      return true;
    } catch { /* servidor fora do ar: a reconexão tenta de novo */ return false; } finally {
      busy = null;
      if (again) { again = false; schedule(); }
    }
  };
  // Agrupa rajadas (várias linhas de log de uma vez) numa busca só.
  // Botão "Atualizar": mesma troca de trechos, então busca, filtros e grupos abertos ficam como estão.
  document.querySelectorAll("[data-refresh]").forEach(b => {
    const label = b.textContent;
    let reset;
    b.addEventListener("click", async e => {
      if (e.metaKey || e.ctrlKey || e.shiftKey) return;
      e.preventDefault();
      if (b.ariaBusy === "true") return;
      clearTimeout(reset);
      b.ariaBusy = "true";
      b.textContent = "Atualizando…";
      const [ok] = await Promise.all([refresh(), new Promise(r => setTimeout(r, 400))]);
      b.ariaBusy = null;
      b.textContent = ok ? "Atualizado" : "Não foi possível atualizar";
      reset = setTimeout(() => { b.textContent = label; }, 2500);
    });
  });

  const schedule = () => { timer ??= setTimeout(() => { timer = undefined; refresh(); }, 250); };

  const toast = e => {
    const text = e.phase === "started" ? ["busy", "começou" + (e.trigger === "agendado" ? " (agendado)" : "")]
      : e.phase === "finished" ? { sucesso: ["ok", "concluído"], falha: ["bad", "falhou"] }[e.status] || ["warn", "interrompido"]
      : null;
    if (!text || location.pathname === "/runs/" + e.run_id) return;
    const box = document.getElementById("toasts"), t = document.createElement("div"), a = document.createElement("a");
    box.querySelector(`[data-run-id="${e.run_id}"]`)?.remove();
    t.className = "toast toast-" + text[0];
    t.setAttribute("role", text[0] === "bad" ? "alert" : "status");
    t.dataset.runId = e.run_id;
    a.className = "toast-text";
    a.href = "/runs/" + e.run_id;
    a.textContent = `${e.name}: ${text[1]}`;
    t.append(a);
    box.append(t);
    armToast(t);
  };

  const state = on => {
    badge.hidden = false;
    badge.className = "live " + (on ? "on" : "off");
    badge.textContent = on ? "Ao vivo" : "Reconectando…";
  };
  setInterval(() => { if (!document.hidden) refresh(); }, 60000); // "em 5 min" e backups que não rodaram
  let wait = 1000;
  const connect = () => {
    const ws = new WebSocket((location.protocol === "https:" ? "wss://" : "ws://") + location.host + "/ws");
    ws.onopen = () => { wait = 1000; state(true); refresh(); }; // recupera o que mudou enquanto estava fora
    ws.onmessage = m => {
      const e = JSON.parse(m.data);
      toast(e);
      if (regions().some(el => el.dataset.live.split(" ").includes(e.type) &&
        (!el.dataset.run || +el.dataset.run === e.run_id))) schedule();
    };
    ws.onclose = () => {
      state(false);
      // Sem WebSocket (ex.: proxy que não o repassa) isto vira uma atualização periódica.
      setTimeout(() => { refresh(); connect(); }, wait);
      wait = Math.min(wait * 2, 10000);
    };
  };

  paint();
  elapsed();
  setInterval(elapsed, 1000);
  setInterval(() => { if (!document.hidden) refresh(); }, 60000); // textos como "há 5 min"
  connect();
}

// Seletor de container com busca, agrupado em Ligados/Parados.
// O <select> original continua sendo a fonte da verdade (vai no formulário e
// dispara "change"); este componente só o substitui visualmente.
function containerPicker(select, labels) {
  const el = (tag, cls, text) => {
    const e = document.createElement(tag);
    if (cls) e.className = cls;
    if (text !== undefined) e.textContent = text;
    return e;
  };
  const kindLabel = k => (k === "volume" ? "Volumes" : labels[k] || k);

  const wrap = el("div", "picker");
  const trigger = el("button", "picker-trigger");
  trigger.type = "button";
  trigger.setAttribute("aria-haspopup", "listbox");
  trigger.setAttribute("aria-labelledby", "source-label");
  const panel = el("div", "picker-panel");
  panel.hidden = true;
  const search = el("input", "picker-search");
  search.type = "search";
  search.placeholder = "Buscar por nome ou imagem…";
  search.setAttribute("aria-label", "Buscar container");
  const list = el("ul", "picker-list");
  list.setAttribute("role", "listbox");
  panel.append(search, list);
  wrap.append(trigger, panel);
  select.after(wrap);
  select.classList.add("sr-only");
  select.required = false; // o bloqueio do formulário já impede salvar sem escolher
  select.tabIndex = -1;

  // Conteúdo de uma linha (usado na lista e no botão).
  const row = o => {
    const d = o.dataset, frag = document.createDocumentFragment();
    const dot = el("span", "dot " + (d.running === "true" ? "on" : "off"));
    dot.title = d.running === "true" ? "Ligado" : "Parado";
    const main = el("span", "picker-main");
    main.append(el("strong", "", o.value), el("small", "", d.image || ""));
    frag.append(dot, main, el("span", "badge kind-" + d.kind, kindLabel(d.kind)));
    return frag;
  };

  const options = () => [...select.querySelectorAll("option")].filter(o => o.value);
  let active = -1;
  const items = () => [...list.querySelectorAll(".picker-item")];
  const setActive = i => {
    const all = items();
    if (!all.length) return;
    active = (i + all.length) % all.length;
    all.forEach((li, k) => li.classList.toggle("active", k === active));
    all[active].scrollIntoView({ block: "nearest" });
  };

  const renderTrigger = () => {
    const o = select.selectedOptions[0];
    trigger.replaceChildren();
    if (o && o.value) trigger.append(row(o));
    else trigger.append(el("span", "picker-placeholder",
      select.disabled ? "Nenhum container disponível" : "Selecione o container de origem"));
    trigger.append(el("span", "picker-caret"));
    trigger.disabled = select.disabled;
  };

  const renderList = () => {
    const q = search.value.trim().toLowerCase();
    list.replaceChildren();
    active = -1;
    for (const g of select.querySelectorAll("optgroup")) {
      const opts = [...g.querySelectorAll("option")].filter(o =>
        !q || o.value.toLowerCase().includes(q) || (o.dataset.image || "").toLowerCase().includes(q));
      if (!opts.length) continue;
      const head = el("li", "picker-group");
      head.append(el("span", "", g.label), el("span", "picker-count", String(opts.length)));
      list.append(head);
      for (const o of opts) {
        const li = el("li", "picker-item");
        li.setAttribute("role", "option");
        li.dataset.value = o.value;
        li.setAttribute("aria-selected", String(o.selected));
        li.append(row(o));
        li.addEventListener("mousedown", e => { e.preventDefault(); choose(o.value); });
        list.append(li);
      }
    }
    if (!list.children.length) list.append(el("li", "picker-empty",
      options().length ? `Nenhum container encontrado para “${search.value}”.` : "Nenhum container."));
  };

  const open = () => {
    if (select.disabled) return;
    panel.hidden = false;
    wrap.classList.add("open");
    trigger.setAttribute("aria-expanded", "true");
    search.value = "";
    renderList();
    const sel = items().findIndex(li => li.getAttribute("aria-selected") === "true");
    if (sel >= 0) setActive(sel);
    search.focus();
  };
  const close = (focus = true) => {
    panel.hidden = true;
    wrap.classList.remove("open");
    trigger.setAttribute("aria-expanded", "false");
    if (focus) trigger.focus();
  };
  const choose = v => {
    select.value = v;
    select.dispatchEvent(new Event("change", { bubbles: true }));
    renderTrigger();
    close();
  };

  trigger.addEventListener("click", () => (panel.hidden ? open() : close()));
  trigger.addEventListener("keydown", e => {
    if (["ArrowDown", "Enter", " "].includes(e.key)) { e.preventDefault(); open(); }
  });
  search.addEventListener("input", () => { renderList(); if (items().length) setActive(0); });
  search.addEventListener("keydown", e => {
    if (e.key === "ArrowDown") { e.preventDefault(); setActive(active + 1); }
    else if (e.key === "ArrowUp") { e.preventDefault(); setActive(active - 1); }
    else if (e.key === "Enter") { e.preventDefault(); const li = items()[active]; if (li) choose(li.dataset.value); }
    else if (e.key === "Escape") { e.preventDefault(); close(); }
    else if (e.key === "Tab") close(false);
  });
  document.addEventListener("mousedown", e => { if (!wrap.contains(e.target) && !panel.hidden) close(false); });

  renderTrigger();
  return { update: () => { renderTrigger(); if (!panel.hidden) renderList(); } };
}

// Lista suspensa no visual do app, no lugar da nativa do sistema operacional.
// O <select> continua no formulário e dispara "change"; sem JS, ele aparece normalmente.
function selectMenu(select) {
  const el = (tag, cls) => Object.assign(document.createElement(tag), { className: cls });
  const id = "menu-" + (select.id || select.name);
  const wrap = el("div", "picker picker-select");
  const trigger = Object.assign(el("button", "picker-trigger"), { type: "button" });
  const text = el("span", "picker-text");
  const list = Object.assign(el("ul", "picker-list picker-panel"), { id, hidden: true });
  const label = select.getAttribute("aria-label") || select.labels[0]?.firstChild.textContent.trim() || "";
  trigger.setAttribute("role", "combobox");
  trigger.setAttribute("aria-haspopup", "listbox");
  trigger.setAttribute("aria-controls", id);
  trigger.setAttribute("aria-expanded", "false");
  trigger.setAttribute("aria-label", label);
  list.setAttribute("role", "listbox");
  list.setAttribute("aria-label", label);
  trigger.append(text, el("span", "picker-caret"));
  wrap.append(trigger, list);
  select.after(wrap);
  select.classList.add("sr-only");
  select.tabIndex = -1;
  select.setAttribute("aria-hidden", "true");

  const sync = () => {
    text.textContent = select.selectedOptions[0]?.textContent.trim() || "";
    trigger.disabled = select.disabled;
  };
  // O resto do código escreve em select.value, o que não dispara evento nenhum.
  const native = Object.getOwnPropertyDescriptor(HTMLSelectElement.prototype, "value");
  Object.defineProperty(select, "value", { get: () => native.get.call(select), set: v => { native.set.call(select, v); sync(); } });

  let active = -1, typed = "", timer;
  const setActive = i => {
    const all = [...list.children];
    active = Math.max(0, Math.min(i, all.length - 1));
    all.forEach((li, k) => li.classList.toggle("active", k === active));
    if (!all[active]) return;
    trigger.setAttribute("aria-activedescendant", all[active].id);
    all[active].scrollIntoView({ block: "nearest" });
  };
  const open = () => {
    if (!list.hidden) return;
    list.replaceChildren(...[...select.options].map((o, i) => {
      const li = Object.assign(el("li", "picker-item"), { id: `${id}-${i}`, textContent: o.textContent.trim() });
      li.setAttribute("role", "option");
      li.setAttribute("aria-selected", String(o.selected));
      return li;
    }));
    list.hidden = false;
    wrap.classList.add("open");
    trigger.setAttribute("aria-expanded", "true");
    // Abre para o lado e para cima quando não cabe na tela.
    wrap.classList.remove("to-left", "to-top");
    const box = list.getBoundingClientRect(), field = trigger.getBoundingClientRect();
    wrap.classList.toggle("to-left", box.right > document.documentElement.clientWidth - 8);
    wrap.classList.toggle("to-top", box.bottom > innerHeight && field.top > box.height + 8);
    setActive(select.selectedIndex);
  };
  const close = () => {
    list.hidden = true;
    wrap.classList.remove("open");
    trigger.setAttribute("aria-expanded", "false");
    trigger.removeAttribute("aria-activedescendant");
  };
  const choose = i => {
    close();
    if (i < 0 || i === select.selectedIndex) return;
    select.selectedIndex = i;
    sync();
    select.dispatchEvent(new Event("change", { bubbles: true }));
  };

  trigger.addEventListener("click", () => (list.hidden ? open() : close()));
  trigger.addEventListener("keydown", e => {
    if (e.metaKey || e.ctrlKey || e.altKey) return;
    const shown = !list.hidden, move = { ArrowDown: active + 1, ArrowUp: active - 1, Home: 0, End: select.options.length - 1 }[e.key];
    if (move !== undefined) { e.preventDefault(); if (shown) setActive(move); else open(); }
    else if (e.key === "Enter" || (e.key === " " && !typed)) { e.preventDefault(); if (shown) choose(active); else open(); }
    else if (e.key === "Escape" && shown) { e.preventDefault(); close(); }
    else if (e.key === "Tab") close();
    else if (e.key.length === 1) { // digitar vai até a opção que começa assim
      e.preventDefault();
      clearTimeout(timer);
      timer = setTimeout(() => { typed = ""; }, 700);
      typed += e.key.toLowerCase();
      open();
      const i = [...select.options].findIndex(o => o.textContent.trim().toLowerCase().startsWith(typed));
      if (i >= 0) setActive(i);
    }
  });
  list.addEventListener("mousedown", e => e.preventDefault()); // o foco fica no campo
  list.addEventListener("click", e => {
    e.preventDefault(); // dentro de um <label>, o clique iria para o <select>
    const i = [...list.children].indexOf(e.target.closest("li"));
    if (i >= 0) choose(i);
  });
  trigger.addEventListener("blur", close);
  select.addEventListener("focus", () => trigger.focus()); // clique no rótulo
  addEventListener("pageshow", sync); // o navegador restaura a escolha ao voltar
  sync();
}

// Toast: botão de fechar e tempo na tela. As falhas ficam até serem fechadas; o resto
// some sozinho, com mais tempo para textos longos e parado enquanto o mouse ou o foco está nele.
function armToast(t) {
  const x = document.createElement("button");
  x.type = "button";
  x.className = "toast-close";
  x.setAttribute("aria-label", "Fechar aviso");
  x.textContent = "×";
  x.addEventListener("click", () => t.remove());
  t.append(x);
  if (t.classList.contains("toast-bad")) return;
  let timer;
  const start = () => { clearTimeout(timer); timer = setTimeout(() => t.remove(), Math.max(6000, t.textContent.length * 80)); };
  const hold = () => clearTimeout(timer);
  t.addEventListener("mouseenter", hold);
  t.addEventListener("focusin", hold);
  t.addEventListener("mouseleave", start);
  t.addEventListener("focusout", start);
  start();
}
document.addEventListener("DOMContentLoaded", () => document.querySelectorAll("#toasts .toast").forEach(armToast));

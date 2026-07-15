(function () {
  var container = document.querySelector('[data-marker="search-filters"]');
  if (!container) return JSON.stringify({ error: "search-filters container not found" });

  function clean(s) { return (s || "").replace(/\s+/g, " ").trim(); }

  // Title = first label_* node with text. Option <label>s use different classes, so
  // this reliably skips them; the title renders before its controls in document order.
  function titleIn(el) {
    var cands = el.querySelectorAll('[class*="label_"]');
    for (var i = 0; i < cands.length; i++) {
      var t = clean(cands[i].textContent);
      if (t) return t;
    }
    return "";
  }

  // Nearest preceding sibling that carries a title. Segmented selects keep their
  // title outside the control block, so this recovers it.
  function precedingTitle(block) {
    var cur = block;
    for (var up = 0; up < 4 && cur; up++) {
      var sib = cur.previousElementSibling;
      while (sib) {
        var st = titleIn(sib);
        if (st) return st;
        if (sib.matches && sib.matches('[class*="label_"]')) {
          var d = clean(sib.textContent);
          if (d) return d;
        }
        sib = sib.previousElementSibling;
      }
      cur = cur.parentElement;
    }
    return "";
  }

  // Visible text tied to an option control. Tiles/chips carry their own text; radio
  // and checkbox inputs keep it on the wrapping <label>.
  function optionLabel(el) {
    var own = clean(el.textContent);
    if (own) return own;
    var lab = el.closest("label") || el.parentElement;
    var hops = 0;
    while (lab && !clean(lab.textContent) && hops < 3) { lab = lab.parentElement; hops++; }
    return lab ? clean(lab.textContent) : "";
  }

  // Largest ancestor of `anchor` that still contains controls of only this one key.
  function blockFor(anchor, key) {
    var el = anchor;
    while (el.parentElement && el.parentElement !== container) {
      var p = el.parentElement;
      var hasOther = Array.from(p.querySelectorAll("[data-marker]")).some(function (x) {
        var k = keyOf(x.getAttribute("data-marker"));
        return k && k !== key;
      });
      if (hasOther) break;
      el = p;
    }
    return el;
  }

  function keyOf(m) {
    var pm = m.match(/^params\[(\d+)\]/);
    if (pm) return "param:" + pm[1];
    if (/^price-(from|to)/.test(m)) return "price";
    // Seller-type segmented select ("Продавцы": Все/Частные/Компании) — no params[] id.
    if (/^user(\/|$)/.test(m)) return "user";
    // "С Авито Доставкой" toggle uses a bare "d/checkbox/…" marker instead of params[].
    if (/^d\/checkbox\//.test(m)) return "param:d";
    return null;
  }

  // ---- Pass 1: marker-based params -----------------------------------------
  var groups = new Map(); // key -> { els:[] }
  Array.from(container.querySelectorAll("[data-marker]")).forEach(function (el) {
    // Skip Avito's internal filter-item-hidden fields (Вид телефона, Тип телефона,
    // "Открытие в сегменте", the duplicate hidden Состояние) — they carry no user options.
    if (el.closest('[class*="filter-item-hidden"]')) return;
    var key = keyOf(el.getAttribute("data-marker"));
    if (!key) return;
    if (!groups.has(key)) groups.set(key, { els: [] });
    groups.get(key).els.push(el);
  });

  var out = [];
  groups.forEach(function (g, key) {
    var markers = g.els.map(function (e) { return e.getAttribute("data-marker"); });
    var has = function (re) { return markers.some(function (m) { return re.test(m); }); };
    var block = blockFor(g.els[0], key);

    var paramId = key === "price" ? "price" : key.replace("param:", "");
    var rec = { param_id: paramId, label: "", type: "unknown", options: [] };

    var isSlider = has(/\/slider/);
    var isRange = has(/-from(\/|$)/) && has(/-to(\/|$)/);
    var isMulti = has(/\/multiselect/);
    var isSelect = has(/\/option\(/) && !isSlider;
    var isTiles = has(/\(\d+-root\)$/);
    var checkboxVals = markers
      .map(function (m) { var x = m.match(/\/checkbox\/([^\/]+)$/); return x ? x[1] : null; })
      .filter(function (v) { return v && v !== "toggle"; });

    // Push options matching `re`; group `valIdx` is the option value. Skips synthetics.
    var pushOptions = function (re, valIdx) {
      var seen = {};
      g.els.forEach(function (el) {
        var x = el.getAttribute("data-marker").match(re);
        if (!x) return;
        var v = x[valIdx];
        if (v === "all" || v === "toggle" || seen[v]) return;
        seen[v] = 1;
        rec.options.push({ value: v, label: optionLabel(el) });
      });
    };

    if (key === "price" || isRange) {
      rec.type = "range";
    } else if (isSlider) {
      rec.type = "slider";
      pushOptions(/\/slider-from\/option\((\d+)\)$/, 1);
    } else if (isMulti) {
      rec.type = "multiselect";
      // Brand-style options load once the panel is opened, and "Все опции" moves them
      // into a modal outside this container — so read them from the whole document.
      var pid = "params[" + paramId + "]";
      var seen = {};
      document.querySelectorAll('[data-marker^="' + pid + '/multiselect-button-checkbox("]').forEach(function (el) {
        var x = el.getAttribute("data-marker").match(/multiselect-button-checkbox\(([^)]+)\)/);
        if (!x || seen[x[1]]) return;
        seen[x[1]] = 1;
        rec.options.push({ value: x[1], label: optionLabel(el) });
      });
    } else if (isSelect) {
      rec.type = "select";
      pushOptions(/\/option\(([^)]+)\)$/, 1);
    } else if (isTiles) {
      rec.type = "tiles";
      pushOptions(/\((\d+)-root\)$/, 1);
    } else if (checkboxVals.length === 1 && checkboxVals[0] === "1") {
      rec.type = "boolean";
    } else if (checkboxVals.length) {
      rec.type = "checkbox-group";
      pushOptions(/\/checkbox\/([^\/]+)$/, 1);
    } else if (has(/\/show-button/) || has(/\/hide-button/)) {
      // Some filters (e.g. Цвет) render options as marker-less role=checkbox tiles in
      // the same row, gated behind "Показать ещё". Expander clicks that; read the tiles.
      var row = g.els[0].closest('[class*="root_grid"]') || block;
      var tiles = Array.from(row.querySelectorAll('[role="checkbox"],[role="radio"]'));
      if (tiles.length) {
        rec.type = "checkbox-group";
        tiles.forEach(function (t) {
          var lab = optionLabel(t);
          if (lab && !rec.options.some(function (o) { return o.label === lab; })) {
            rec.options.push({ value: "", label: lab }); // value not exposed in DOM
          }
        });
      } else {
        rec.type = "popup-select"; // options load in a popup on open
      }
    } else if (has(/\/input$/)) {
      rec.type = "text";
    } else {
      rec.type = "popup-select";
    }

    rec.label = titleIn(block);
    if (!rec.label && rec.type === "boolean") {
      var cb = g.els.filter(function (e) { return /\/checkbox\/1$/.test(e.getAttribute("data-marker")); })[0];
      if (cb) rec.label = optionLabel(cb);
    }
    if (!rec.label) rec.label = precedingTitle(block) || clean(block.textContent).slice(0, 40);

    if (rec.label) out.push(rec);
  });

  // ---- Pass 2: marker-less checkbox groups (Коробка передач, Страна бренда…) --
  // These render as plain <input> checkboxes with no params[] marker. Walk the
  // container in document order, starting a new group at each bold header and
  // attaching the checkboxes that follow it.
  var byLabel = {};
  out.forEach(function (f) { byLabel[f.label.toLowerCase()] = f; });

  var seq = Array.from(container.querySelectorAll(
    '[class*="header-xm"], input[type="checkbox"], input[type="radio"]'
  ));
  var cur = null;
  var structural = [];
  seq.forEach(function (el) {
    // Skip controls inside an opened multiselect (its options belong to Pass 1).
    if (el.closest('[data-marker*="multiselect"], [data-marker$="/list"]')) return;
    if (el.closest('[class*="filter-item-hidden"]')) return; // internal hidden fields
    if (el.matches('[class*="header-xm"]')) {
      cur = { label: clean(el.textContent), opts: [] };
      if (cur.label) structural.push(cur);
      return;
    }
    if (!cur) return;
    var lab = el.closest("label");
    var txt = lab ? clean(lab.textContent) : "";
    if (txt && txt.length < 60) {
      var val = el.getAttribute("value");
      if (val === "on" || val === "" ) val = null;
      cur.opts.push({ value: val || "", label: txt });
    }
  });

  structural.forEach(function (grp) {
    if (!grp.opts.length) return;
    // Section headers (e.g. "Дополнительно") group other standalone filters rather
    // than real options — skip when every entry is itself an extracted filter.
    var allAreFilters = grp.opts.every(function (o) { return byLabel[o.label.toLowerCase()]; });
    if (allAreFilters) return;
    var existing = byLabel[grp.label.toLowerCase()];
    if (existing) {
      if (!existing.options.length) existing.options = grp.opts; // fill blanks only
    } else {
      var rec = { param_id: "", label: grp.label, type: "checkbox-group", options: grp.opts };
      out.push(rec);
      byLabel[grp.label.toLowerCase()] = rec;
    }
  });

  // ---- Pass 3: the "Все опции" modal ---------------------------------------
  // Clicking "Все опции" opens a modal (rendered in a portal outside the filters
  // container) with dozens of equipment params grouped under bold headers, each a
  // params[ID]/checkbox/VAL group. Sweep everything outside the container.
  function extractModal() {
    var seq = Array.from(document.querySelectorAll('[class*="header-xm"], [data-marker*="/checkbox/"]'))
      .filter(function (el) { return !container.contains(el); });
    var groups = [];
    var cur = null;
    seq.forEach(function (el) {
      if (el.matches('[class*="header-xm"]')) {
        cur = { param_id: "", label: clean(el.textContent), type: "checkbox-group", options: [] };
        if (cur.label) groups.push(cur);
        return;
      }
      if (!cur) return;
      var m = el.getAttribute("data-marker").match(/params\[(\d+)\]\/checkbox\/([^\/]+)$/);
      if (!m || m[2] === "toggle") return;
      if (!cur.param_id) cur.param_id = m[1];
      if (cur.options.some(function (o) { return o.value === m[2]; })) return;
      cur.options.push({ value: m[2], label: optionLabel(el) });
    });
    return groups.filter(function (g) { return g.options.length; });
  }

  var modalGroups = extractModal();
  if (modalGroups.length) {
    // The container "Опции" is just a 3-item preview of these groups — drop it.
    out = out.filter(function (f) { return !(f.param_id === "" && f.label === "Опции"); });
    var haveParam = {};
    out.forEach(function (f) { if (f.param_id) haveParam[f.param_id] = 1; });
    modalGroups.forEach(function (g) {
      if (haveParam[g.param_id]) return;
      haveParam[g.param_id] = 1;
      out.push(g);
    });
  }

  // ---- Cleanup ---------------------------------------------------------------
  // Vacancy multiselects render section headers such as "Популярные" and "Все"
  // in a portal. Pass 2 may see their inputs as standalone groups, but they are
  // options of the marker-based multiselect and are harvested by Go while scrolling.
  var profession = out.find(function (f) {
    return f.type === "multiselect" && f.label.toLowerCase() === "профессия";
  });
  var popularProfessions = out.find(function (f) {
    return f.param_id === "" && f.label.toLowerCase() === "популярные";
  });
  if (profession && popularProfessions) {
    var professionValues = {};
    profession.options.forEach(function (o) { professionValues[o.value] = 1; });
    popularProfessions.options.forEach(function (o) {
      if (!professionValues[o.value]) {
        professionValues[o.value] = 1;
        profession.options.push(o);
      }
    });
  }
  out = out.filter(function (f) { return f.param_id !== ""; });

  // A single-option checkbox that shares its section title with another filter is
  // really a standalone toggle (e.g. the rating toggle sitting under the "Продавцы"
  // header, next to the seller-type select) — label it by its own option instead.
  var labelCount = {};
  out.forEach(function (f) { labelCount[f.label] = (labelCount[f.label] || 0) + 1; });
  out.forEach(function (f) {
    if (f.type === "checkbox-group" && f.options.length === 1 && labelCount[f.label] > 1 && f.options[0].label) {
      f.label = f.options[0].label;
    }
  });

  // Avito renders some filters twice (e.g. "Состояние" appears both in the primary
  // block and in the advanced section). Drop later duplicates with an identical
  // label + option-value set.
  var seenSig = {};
  out = out.filter(function (f) {
    var sig = f.label + "|" + f.options.map(function (o) { return o.value; }).sort().join(",");
    if (seenSig[sig]) return false;
    seenSig[sig] = 1;
    return true;
  });

  return JSON.stringify({ filters: out });
})();

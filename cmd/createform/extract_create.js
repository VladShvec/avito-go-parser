// Extracts every field of the "подать объявление" (create ad) form after a category
// has been chosen. Each field is wrapped in [data-marker="field"] and backed by a
// native <select>/<input>/<textarea> (custom widgets keep a hidden native control),
// so we read options straight off the real controls where possible.
(function () {
  function clean(s) { return (s || "").replace(/\s+/g, " ").trim(); }

  // The field title lives in a `<...>/label` element that precedes the [data-marker="field"]
  // wrapper (they are siblings under one param container), so search preceding siblings
  // and ancestors — not inside the field.
  function labelFor(f) {
    var el = f;
    for (var up = 0; up < 4 && el; up++) {
      var sib = el.previousElementSibling;
      while (sib) {
        if (sib.matches && sib.matches('[data-marker$="/label"]')) {
          var t = clean(sib.textContent);
          if (t) return t;
        }
        var inner = sib.querySelector && sib.querySelector('[data-marker$="/label"]');
        if (inner) { var it = clean(inner.textContent); if (it) return it; }
        sib = sib.previousElementSibling;
      }
      el = el.parentElement;
    }
    return "";
  }

  var out = [];
  var seen = {};

  document.querySelectorAll('[data-marker="field"]').forEach(function (f) {
    // Skip a field wrapper that merely contains other field wrappers (avoid dupes).
    if (f.querySelector('[data-marker="field"]')) return;

    var label = labelFor(f);
    if (!label) {
      var l = f.querySelector("label, [class*='label']");
      label = l ? clean(l.textContent) : "";
    }

    var rec = { label: label, name: "", type: "unknown", required: false, options: [] };

    var sel = f.querySelector("select");
    var ta = f.querySelector("textarea");
    var inp = f.querySelector('input:not([type="hidden"])');
    var checks = f.querySelectorAll('input[type="checkbox"]');
    var radios = f.querySelectorAll('input[type="radio"]');

    if (sel) {
      rec.type = "select";
      rec.name = sel.getAttribute("name") || "";
      rec.options = Array.from(sel.options)
        .filter(function (o) { return o.value !== "" && !o.disabled; })
        .map(function (o) { return { value: o.value, label: clean(o.textContent) }; });
    } else if (checks.length === 1) {
      rec.type = "boolean";
      rec.name = checks[0].getAttribute("name") || "";
    } else if (checks.length) {
      rec.type = "checkbox-group";
      rec.name = checks[0].getAttribute("name") || "";
      checks.forEach(function (c) {
        var lab = c.closest("label") || c.parentElement;
        rec.options.push({ value: c.getAttribute("value") || "", label: lab ? clean(lab.textContent) : "" });
      });
    } else if (radios.length) {
      rec.type = "radio-group";
      rec.name = radios[0].getAttribute("name") || "";
      radios.forEach(function (c) {
        var lab = c.closest("label") || c.parentElement;
        rec.options.push({ value: c.getAttribute("value") || "", label: lab ? clean(lab.textContent) : "" });
      });
    } else if (ta) {
      rec.type = "textarea";
      rec.name = ta.getAttribute("name") || "";
      rec.placeholder = ta.getAttribute("placeholder") || "";
    } else if (inp) {
      rec.type = inp.getAttribute("type") || "text";
      rec.name = inp.getAttribute("name") || "";
      rec.placeholder = inp.getAttribute("placeholder") || "";
    } else if (f.querySelector('[data-marker="images"], [data-marker="images/drop-zone"]')) {
      rec.type = "images";
    } else {
      // Custom widget without a native control: fall back to /option() markers.
      f.querySelectorAll('[data-marker*="/option("]').forEach(function (o) {
        var m = o.getAttribute("data-marker").match(/\/option\(([^)]+)\)/);
        if (m) rec.options.push({ value: m[1], label: clean(o.textContent) });
      });
      if (rec.options.length) rec.type = "select";
    }

    // Field identity marker slug (e.g. "color", "pts") when no form name is present.
    if (!rec.name) {
      var ctrl = f.querySelector('[data-marker]:not([data-marker="field"]):not([data-marker$="/label"])');
      if (ctrl) rec.name = ctrl.getAttribute("data-marker").split("/")[0];
    }

    // A few structural fields (Описание, Цена) have no /label marker — fall back to a
    // known name or the control's placeholder, and reject pure-symbol labels like "₽".
    if (!label || /^[^0-9A-Za-zА-Яа-яЁё]+$/.test(label)) {
      var known = { description: "Описание", price: "Цена" };
      label = known[rec.name] || rec.placeholder || rec.name || label;
      rec.label = label;
    }

    rec.required = !!f.querySelector('[class*="required"], [class*="Required"]');

    var key = label + "|" + rec.name;
    if ((label || rec.name) && !seen[key]) {
      seen[key] = 1;
      out.push(rec);
    }
  });

  return JSON.stringify(out);
})();

// Expands collapsed filter controls so the extractor can see every option.
// Returns the number of newly-clicked elements; call repeatedly until it returns 0.
// Idempotent: each element is clicked at most once (marked via dataset), and
// multiselects are only opened when their option list isn't already present.
(function () {
  var c = document.querySelector('[data-marker="search-filters"]');
  if (!c) return 0;
  var n = 0;

  function click(el) {
    if (!el || el.dataset.avitoExpanded) return;
    el.dataset.avitoExpanded = "1";
    try { el.click(); n++; } catch (e) {}
  }

  // "Показать ещё" on expandable checkbox lists (Страна бренда, Опции, body types).
  // NB: we deliberately skip multiselect "Все опции" — it swaps the readable inline
  // brand list for a modal that the extractor can't see.
  c.querySelectorAll('[data-marker$="/show-button"], [data-marker$="/more-button"]').forEach(click);

  // Text-based expanders, but never collapse or open the "all options" modal.
  c.querySelectorAll('a, button, [role="button"]').forEach(function (e) {
    var t = (e.textContent || "").toLowerCase();
    if (/скрыть|свернуть|все опции/.test(t)) return;
    if (/показать|ещё|еще/.test(t)) click(e);
  });

  // NB: multiselects (Марка) are opened from Go via a real click — a synthetic
  // el.click() doesn't trigger their open handler.

  return n;
})();

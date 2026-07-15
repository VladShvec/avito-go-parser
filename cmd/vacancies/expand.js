// Expands every "Показать ещё" control on the filter page and in open popups.
// Returns the number of newly-clicked elements; Go repeats this until the DOM settles.
(function () {
  var c = document.querySelector('[data-marker="search-filters"]');
  if (!c) return 0;
  var n = 0;

  function click(el) {
    if (!el || el.dataset.avitoExpanded) return;
    el.dataset.avitoExpanded = "1";
    try { el.click(); n++; } catch (e) {}
  }

  // Marker-based expanders may be rendered in a portal outside search-filters.
  document.querySelectorAll(
    '[data-marker$="/show-button"], [data-marker$="/more-button"]'
  ).forEach(click);

  // Some vacancy filters and multiselect sections expose no stable marker.
  // Match the visible action text, including counters such as "Показать ещё 25".
  document.querySelectorAll('a, button, [role="button"]').forEach(function (e) {
    var t = (e.textContent || "").replace(/\s+/g, " ").trim().toLowerCase();
    if (/^показать\s+(ещё|еще)(\s+\d+)?$/.test(t)) click(e);
  });

  return n;
})();

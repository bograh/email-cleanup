// Small UI glue for the dashboard. htmx does the heavy lifting.
(function () {
  function senderBoxes() {
    return document.querySelectorAll('input[name="senders"][form="bulk-form"]');
  }

  function updateBulk() {
    var bar = document.getElementById('bulk-form');
    if (!bar) return;
    var n = 0;
    senderBoxes().forEach(function (cb) { if (cb.checked) n++; });
    bar.classList.toggle('hidden', n === 0);
    bar.classList.toggle('flex', n > 0);
    var count = bar.querySelector('[data-selected-count]');
    if (count) count.textContent = String(n);
  }

  document.addEventListener('click', function (e) {
    var card = e.target.closest('[data-category]');
    if (card) {
      var filters = document.getElementById('filters');
      filters.querySelector('input[name="category"]').value = card.dataset.category;
      document.querySelectorAll('[data-category]').forEach(function (c) {
        c.classList.toggle('ring-2', c === card);
      });
      htmx.trigger(filters, 'change');
      return;
    }
    if (e.target.closest('[data-close-modal]')) {
      document.getElementById('modal').innerHTML = '';
    }
  });

  document.addEventListener('change', function (e) {
    if (e.target.matches('[data-select-all]')) {
      senderBoxes().forEach(function (cb) { cb.checked = e.target.checked; });
    }
    if (e.target.matches('[data-select-all], input[name="senders"]')) updateBulk();
  });

  document.addEventListener('htmx:afterSettle', updateBulk);
})();

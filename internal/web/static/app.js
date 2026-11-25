// Small UI glue for the dashboard. htmx does the heavy lifting.
(function () {
  // Selected sender emails. Kept here (not in the DOM) so a selection survives
  // the sender table being re-rendered when filters or search change.
  var selected = new Set();

  function visibleBoxes() {
    return document.querySelectorAll('input[data-sender-select]');
  }

  // Mirror the selection into the bulk bar: hidden inputs, count, visibility,
  // and the checked state of whatever rows are currently on screen.
  function renderSelection() {
    var bar = document.getElementById('bulk-form');
    if (!bar) return;

    // Drop senders whose row is visible but no longer selectable (kept/cleaned).
    document.querySelectorAll('[data-sender-row]').forEach(function (row) {
      if (!row.querySelector('input[data-sender-select]')) selected.delete(row.dataset.senderRow);
    });

    var boxes = visibleBoxes();
    var allChecked = boxes.length > 0;
    boxes.forEach(function (cb) {
      cb.checked = selected.has(cb.value);
      if (!cb.checked) allChecked = false;
    });
    var selectAll = document.querySelector('[data-select-all]');
    if (selectAll) selectAll.checked = allChecked;

    var holder = bar.querySelector('[data-selected-inputs]');
    holder.textContent = '';
    selected.forEach(function (email) {
      var input = document.createElement('input');
      input.type = 'hidden';
      input.name = 'senders';
      input.value = email;
      holder.appendChild(input);
    });

    var n = selected.size;
    bar.classList.toggle('hidden', n === 0);
    bar.classList.toggle('flex', n > 0);
    bar.querySelector('[data-selected-count]').textContent = String(n);
  }

  // Highlight the card matching the active category filter. The overview is
  // re-rendered by htmx after syncs and actions, so this runs after every swap.
  function syncCategoryCards() {
    var filters = document.getElementById('filters');
    if (!filters) return;
    var current = filters.querySelector('input[name="category"]').value;
    document.querySelectorAll('[data-category]').forEach(function (c) {
      c.classList.toggle('ring-2', c.dataset.category === current);
    });
  }

  document.addEventListener('click', function (e) {
    var card = e.target.closest('[data-category]');
    if (card) {
      var filters = document.getElementById('filters');
      if (!filters) return;
      filters.querySelector('input[name="category"]').value = card.dataset.category;
      syncCategoryCards();
      htmx.trigger(filters, 'change');
      return;
    }
    if (e.target.closest('[data-clear-selection]')) {
      selected.clear();
      renderSelection();
      return;
    }
    if (e.target.closest('[data-close-modal]')) {
      document.getElementById('modal').innerHTML = '';
    }
  });

  document.addEventListener('change', function (e) {
    if (e.target.matches('[data-select-all]')) {
      visibleBoxes().forEach(function (cb) {
        if (e.target.checked) selected.add(cb.value);
        else selected.delete(cb.value);
      });
      renderSelection();
    } else if (e.target.matches('input[data-sender-select]')) {
      if (e.target.checked) selected.add(e.target.value);
      else selected.delete(e.target.value);
      renderSelection();
    }
  });

  // After a bulk action runs, its senders are done: start a fresh selection.
  document.addEventListener('htmx:afterRequest', function (e) {
    var path = e.detail.requestConfig && e.detail.requestConfig.path;
    if (path === '/actions/bulk' && e.detail.successful) {
      selected.clear();
      renderSelection();
    }
  });

  // htmx doesn't swap error responses; surface their message instead of doing nothing.
  document.addEventListener('htmx:responseError', function (e) {
    var msg = (e.detail.xhr && e.detail.xhr.responseText || '').trim();
    window.alert(msg || 'Request failed (' + e.detail.xhr.status + ').');
  });

  document.addEventListener('htmx:afterSettle', function () {
    renderSelection();
    syncCategoryCards();
  });
})();

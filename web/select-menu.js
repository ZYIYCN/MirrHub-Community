// 自定义单选弹出菜单（macOS 风格）：替换弹窗内原生 <select> 的下拉外观。
// 原 select 保留在 DOM 中（视觉隐藏）作为数据源，选中后同步 value 并派发
// input/change 事件，既有实时保存、语言切换等逻辑无需改动。
(function () {
  'use strict';
  const enhanced = new WeakMap(); // select -> {trigger, valueEl}
  let openState = null; // {select, trigger, menu, activeIndex}

  function inScope(select) {
    return !!select.closest('dialog');
  }

  function sync(select) {
    const rec = enhanced.get(select);
    if (!rec) return;
    const opt = select.options[select.selectedIndex];
    const text = opt ? opt.textContent : '';
    if (rec.valueEl.textContent !== text) rec.valueEl.textContent = text;
    rec.trigger.disabled = select.disabled;
    rec.trigger.setAttribute('aria-disabled', String(select.disabled));
  }

  function enhance(select) {
    if (enhanced.has(select) || !inScope(select)) return;
    const trigger = document.createElement('button');
    trigger.type = 'button';
    trigger.className = 'sm-trigger';
    trigger.setAttribute('aria-haspopup', 'listbox');
    trigger.setAttribute('aria-expanded', 'false');
    const valueEl = document.createElement('span');
    valueEl.className = 'sm-value';
    trigger.append(valueEl);
    select.classList.add('sm-native');
    select.setAttribute('aria-hidden', 'true');
    select.tabIndex = -1;
    select.after(trigger);
    enhanced.set(select, {trigger, valueEl});
    sync(select);

    trigger.addEventListener('click', (event) => {
      event.preventDefault();
      event.stopPropagation();
      if (select.disabled) return;
      if (openState && openState.select === select) closeMenu(true);
      else openMenu(select);
    });
    trigger.addEventListener('keydown', (event) => {
      if (select.disabled) return;
      if (['ArrowDown', 'ArrowUp', 'Enter', ' '].includes(event.key)) {
        event.preventDefault();
        openMenu(select);
      }
    });
    // 点击行标题时 label 会把 click 转发给隐藏的 select，拦截并改为打开菜单，
    // 避免原生下拉弹出。
    select.addEventListener('click', (event) => {
      event.preventDefault();
      if (!select.disabled && !(openState && openState.select === select)) openMenu(select);
    });
    select.addEventListener('change', () => sync(select));
  }

  // macOS 滑杆：填充比例 CSS 变量。
  function syncSlider(input) {
    const min = parseFloat(input.min || '0');
    const max = parseFloat(input.max || '100');
    const val = parseFloat(input.value || '0');
    const pct = max > min ? ((val - min) / (max - min)) * 100 : 0;
    input.style.setProperty('--fill', pct + '%');
  }

  function enhanceSlider(input) {
    if (input.dataset.macSlider) return;
    input.dataset.macSlider = '1';
    input.classList.add('mac-slider');
    const wrap = document.createElement('span');
    wrap.className = 'slider-wrap';
    input.before(wrap);
    wrap.append(input);
    syncSlider(input);
    input.addEventListener('input', () => syncSlider(input));
    input.addEventListener('change', () => syncSlider(input));
  }

  function scan(root) {
    const scope = root && root.querySelectorAll ? root : document;
    scope.querySelectorAll('dialog select').forEach(enhance);
    scope.querySelectorAll('dialog input[type=range]').forEach(enhanceSlider);
    if (root && root.tagName === 'SELECT') enhance(root);
  }

  function closeMenu(refocus) {
    if (!openState) return;
    const {trigger, menu} = openState;
    menu.remove();
    trigger.setAttribute('aria-expanded', 'false');
    openState = null;
    if (refocus) trigger.focus();
  }

  function choose(select, index) {
    const opt = select.options[index];
    if (!opt || opt.disabled) return;
    const changed = select.selectedIndex !== index;
    select.selectedIndex = index;
    sync(select);
    closeMenu(true);
    if (changed) {
      select.dispatchEvent(new Event('input', {bubbles: true}));
      select.dispatchEvent(new Event('change', {bubbles: true}));
    }
  }

  function setActive(index) {
    if (!openState) return;
    const items = openState.menu.querySelectorAll('.sm-option');
    if (!items.length) return;
    index = Math.max(0, Math.min(items.length - 1, index));
    openState.activeIndex = index;
    items.forEach((el, i) => el.classList.toggle('sm-active', i === index));
    items[index].scrollIntoView({block: 'nearest'});
  }

  function openMenu(select) {
    closeMenu(false);
    sync(select);
    const rec = enhanced.get(select);
    const trigger = rec.trigger;
    const menu = document.createElement('div');
    menu.className = 'sm-menu';
    menu.setAttribute('role', 'listbox');
    [...select.options].forEach((opt, index) => {
      const item = document.createElement('button');
      item.type = 'button';
      item.className = 'sm-option' + (index === select.selectedIndex ? ' sm-selected' : '');
      item.setAttribute('role', 'option');
      item.setAttribute('aria-selected', String(index === select.selectedIndex));
      item.disabled = opt.disabled;
      const check = document.createElement('span');
      check.className = 'sm-check';
      if (index === select.selectedIndex) { const img = document.createElement('img'); img.className = 'button-icon sm-check-icon'; img.src = '/assets/icons/check.svg'; img.alt = ''; check.append(img); }
      const label = document.createElement('span');
      label.className = 'sm-option-label';
      label.textContent = opt.textContent;
      item.append(check, label);
      item.addEventListener('click', (event) => {
        event.preventDefault();
        event.stopPropagation();
        choose(select, index);
      });
      item.addEventListener('pointermove', () => setActive(index));
      menu.append(item);
    });
    // 挂到所在 dialog 内，保证在弹窗的 top layer 之上显示。
    (select.closest('dialog') || document.body).append(menu);

    const rect = trigger.getBoundingClientRect();
    const menuWidth = Math.min(320, Math.max(rect.width, 190));
    menu.style.width = menuWidth + 'px';
    const menuHeight = Math.min(menu.scrollHeight, 332);
    const below = window.innerHeight - rect.bottom;
    const top = below >= menuHeight + 10 || below >= rect.top
      ? rect.bottom + 6
      : Math.max(8, rect.top - menuHeight - 6);
    const left = Math.max(8, Math.min(rect.right - menuWidth, window.innerWidth - menuWidth - 8));
    menu.style.top = top + 'px';
    menu.style.left = left + 'px';

    trigger.setAttribute('aria-expanded', 'true');
    openState = {select, trigger, menu, activeIndex: select.selectedIndex};
    setActive(Math.max(0, select.selectedIndex));
    menu.tabIndex = -1;
    menu.focus({preventScroll: true});
  }

  document.addEventListener('pointerdown', (event) => {
    if (!openState) return;
    if (openState.menu.contains(event.target) || openState.trigger.contains(event.target)) return;
    closeMenu(false);
  }, true);

  document.addEventListener('keydown', (event) => {
    if (!openState) return;
    const {select, menu, activeIndex} = openState;
    if (event.key === 'Escape') {
      event.preventDefault();
      event.stopPropagation();
      closeMenu(true);
    } else if (event.key === 'ArrowDown' || event.key === 'ArrowUp') {
      event.preventDefault();
      let next = activeIndex + (event.key === 'ArrowDown' ? 1 : -1);
      while (next >= 0 && next < select.options.length && select.options[next].disabled) {
        next += event.key === 'ArrowDown' ? 1 : -1;
      }
      if (next >= 0 && next < select.options.length) setActive(next);
    } else if (event.key === 'Home') {
      event.preventDefault();
      setActive(0);
    } else if (event.key === 'End') {
      event.preventDefault();
      setActive(select.options.length - 1);
    } else if (event.key === 'Enter' || event.key === ' ') {
      if (menu.contains(document.activeElement) || document.activeElement === menu) {
        event.preventDefault();
        choose(select, activeIndex);
      }
    } else if (event.key === 'Tab') {
      closeMenu(false);
    }
  }, true);

  window.addEventListener('resize', () => closeMenu(false));
  document.addEventListener('scroll', (event) => {
    if (openState && !openState.menu.contains(event.target)) closeMenu(false);
  }, true);

  // 动态生成的 select（社交渠道、Agent 面板等）与选项/禁用状态变化自动同步。
  const observer = new MutationObserver((mutations) => {
    let needScan = false;
    for (const m of mutations) {
      if (m.type === 'childList') needScan = true;
      const target = m.target;
      if (target && target.tagName === 'SELECT') sync(target);
      if (target && target.tagName === 'OPTION' && target.parentElement) sync(target.parentElement);
    }
    if (needScan) scan(document);
  });
  observer.observe(document.documentElement, {
    childList: true, subtree: true, characterData: true,
    attributes: true, attributeFilter: ['disabled'],
  });
  // 程序化赋值（select.value = ...）不产生 DOM 变化，定时同步显示。
  setInterval(() => {
    document.querySelectorAll('dialog select.sm-native').forEach(sync);
    document.querySelectorAll('dialog input[type=range].mac-slider').forEach(syncSlider);
  }, 500);

  if (document.readyState === 'loading') {
    document.addEventListener('DOMContentLoaded', () => scan(document));
  } else {
    scan(document);
  }
})();

// 保存状态提示：成功/保存中不显示，仅失败时显示。
(() => {
  const sel = 'dialog .settings-status, dialog .concurrency-status, dialog .wallpaper-settings-status';
  const sync = (el) => el.classList.toggle('save-failed', /失败|failed|error/i.test(el.textContent || ''));
  const scan = () => document.querySelectorAll(sel).forEach(sync);
  new MutationObserver(scan).observe(document.body, { subtree: true, childList: true, characterData: true });
  scan();
})();

// 带单位字段：单位移到左侧标题后，如「投屏并发（台）」「码率（Mbps）」。
(() => {
  const move = () => document.querySelectorAll('.setting-with-unit > span').forEach((span) => {
    const unit = span.textContent.trim();
    const label = span.closest('label');
    if (!unit || !label || label.dataset.unitMoved) return;
    const title = [...label.childNodes].find((n) => n.nodeType === 3 && n.textContent.trim());
    if (!title) return;
    title.textContent = `${title.textContent.trim()}（${unit}）`;
    span.remove();
    label.dataset.unitMoved = '1';
  });
  new MutationObserver(move).observe(document.body, { subtree: true, childList: true });
  move();
})();

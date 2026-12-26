(function () {
  // A standalone locale page (de, fr) is written in one language: it carries
  // data-page-lang, keeps it, and never writes it to the shared sza-lang key.
  var own = document.documentElement.dataset.pageLang;
  if (window.SzaUiKit && window.SzaUiKit.strings) {
    window.SzaUiKit.strings.uk = {
      'Копировать': 'Копіювати',
      'Скопировано': 'Скопійовано',
      'Выделено - скопируйте вручную (Ctrl+C)': 'Виділено - скопіюйте вручну (Ctrl+C)',
      'Ещё': 'Ще',
      'Закрыть': 'Закрити',
      'Справка': 'Довідка',
      'Развернуть': 'Розгорнути',
      'Свернуть': 'Згорнути',
      'Отмена': 'Скасувати',
      'ОК': 'ОК',
      'Применить': 'Застосувати'
    };
    window.SzaUiKit.strings.de = {
      'Копировать': 'Kopieren',
      'Скопировано': 'Kopiert',
      'Выделено - скопируйте вручную (Ctrl+C)': 'Ausgewählt - manuell kopieren (Ctrl+C)',
      'Ещё': 'Mehr',
      'Закрыть': 'Schließen',
      'Справка': 'Hilfe',
      'Развернуть': 'Erweitern',
      'Свернуть': 'Einklappen',
      'Отмена': 'Abbrechen',
      'ОК': 'OK',
      'Применить': 'Anwenden'
    };
    window.SzaUiKit.strings.fr = {
      'Копировать': 'Copier',
      'Скопировано': 'Copié',
      'Выделено - скопируйте вручную (Ctrl+C)': 'Sélectionné - copier manuellement (Ctrl+C)',
      'Ещё': 'Plus',
      'Закрыть': 'Fermer',
      'Справка': 'Aide',
      'Развернуть': 'Déplier',
      'Свернуть': 'Replier',
      'Отмена': 'Annuler',
      'ОК': 'OK',
      'Применить': 'Appliquer'
    };
  }
  // PAGE-STYLE 4.3 (3.14): icon-only theme toggle with localized aria-label and title
  // naming the next theme action, updated on load, toggle, and language switch.
  var themeLabels = {
    en: { dark: "Switch to light theme", light: "Switch to dark theme" },
    ru: { dark: "Включить светлую тему", light: "Включить тёмную тему" },
    ua: { dark: "Увімкнути світлу тему", light: "Увімкнути темну тему" },
    de: { dark: "Zum hellen Design wechseln", light: "Zum dunklen Design wechseln" },
    fr: { dark: "Passer au thème clair", light: "Passer au thème sombre" },
  };
  function nameTheme(l) {
    var b = document.getElementById("themeBtn");
    if (!b) return;
    var pair = themeLabels[l] || themeLabels.en;
    var label =
      document.documentElement.dataset.theme === "light"
        ? pair.light
        : pair.dark;
    b.setAttribute("aria-label", label);
    b.setAttribute("title", label);
  }
  function setLang(l) {
    if (own) l = own;
    else if (l !== "ru" && l !== "en" && l !== "ua") l = "en";
    document.documentElement.dataset.lang = l;
    document.documentElement.lang = l === "ua" ? "uk" : l;
    nameTheme(l);
    if (!own) {
      try {
        localStorage.setItem("sza-lang", l);
        if (window.history && history.replaceState) {
          var u = new URL(location.href);
          var code = l === "ua" ? "uk" : l;
          if (u.searchParams.get("lang") !== code) {
            u.searchParams.set("lang", code);
            history.replaceState(null, "", u.toString());
          }
        }
      } catch (e) {}
    }
    document.querySelectorAll("[data-set-lang]").forEach(function (b) {
      b.setAttribute("aria-pressed", String(!own && b.dataset.setLang === l));
    });
    var data = window.guideMeta && window.guideMeta[l];
    if (data) {
      document.title = data.title;
      var d = document.querySelector('meta[name="description"]');
      if (d) d.content = data.description;
    }
    if (!own) {
      var hubHref =
        l === "ru"
          ? "https://sza.od.ua/ru/"
          : l === "ua"
            ? "https://sza.od.ua/uk/"
            : "https://sza.od.ua";
      document.querySelectorAll('a[href^="https://sza.od.ua"]').forEach(function (a) {
        if (/^https:\/\/sza\.od\.ua(?:\/(?:ru|uk)\/?|\/)?$/.test(a.getAttribute("href"))) {
          a.setAttribute("href", hubHref);
        }
      });
      var kncHref = "https://knc.sza.od.ua/" + (l === "ru" ? "ru/" : l === "ua" ? "uk/" : "");
      document.querySelectorAll('a[href^="https://knc.sza.od.ua/"]').forEach(function (a) {
        a.setAttribute("href", kncHref);
      });
    }
  }
  // On a de or fr page the footer grid links a sibling's page in that language where the sibling
  // has one (its own hreflang target, each answered 200 on 2026-11-08); the others keep their root.
  var siblingPages = {
    de: { FastMediaSorter_Lite: "lang/de/", CyrFlip: "de/", "doc-html-translate": "de/", StreamsPlayer: "de/", Tourist_Android: "de/", Filler_Android: "index-de.html" },
    fr: { FastMediaSorter_Lite: "lang/fr/", CyrFlip: "fr/", "doc-html-translate": "fr/", StreamsPlayer: "fr/", Tourist_Android: "fr/", Filler_Android: "index-fr.html" },
  };
  document
    .querySelectorAll(".site-footer .container")
    .forEach(function (container) {
      container.insertAdjacentHTML(
        "afterbegin",
        '<p class="footer-tools-title" id="footerToolsTitle"><span data-l="en">More tools by SZA</span><span data-l="ru">Другие инструменты SZA</span><span data-l="ua">Інші інструменти SZA</span><span data-l="de">Weitere Tools von SZA</span><span data-l="fr">Autres outils de SZA</span></p><nav class="tools-grid" aria-labelledby="footerToolsTitle"><a href="https://fastmediasorter.sza.od.ua/"><b>Fast Media Sorter &amp; Organizer</b><span>Android media sorter</span></a><a href="https://serzhyale.github.io/FastMediaSorter_Lite/"><b>Fast Media Sorter &amp; Sharing for Windows</b><span>Windows media and file manager</span></a><a href="https://serzhyale.github.io/FastMediaSorter_WEB/"><b>FastMediaSorter for Web</b><span>Browser media sorter</span></a><a href="https://serzhyale.github.io/CyrFlip/"><b>CyrFlip</b><span>Windows layout fixer</span></a><a href="https://serzhyale.github.io/doc-html-translate/"><b>doc-html-translate</b><span>Windows ebook converter</span></a><a href="https://serzhyale.github.io/StreamsPlayer/"><b>STREAMS Player</b><span>Windows stream player</span></a><a href="https://serzhyale.github.io/StreamsPlayer_Android/"><b>StreamsPlayer</b><span>Android and Wear OS stream player</span></a><a href="https://serzhyale.github.io/OneClickRunner/"><b>OneClickRunner</b><span>Windows tray launcher</span></a><a href="https://serzhyale.github.io/universal-agent-kit/"><b>Universal Agent Kit</b><span>AI-dev methodology</span></a><a href="https://serzhyale.github.io/DeviceInfo_Android/"><b>DeviceInfo</b><span>Android and Wear OS device information</span></a><a href="https://serzhyale.github.io/Tourist_Android/"><b>Tourist</b><span data-l="en">Android and Wear OS hiking kit</span><span data-l="ru">Набор для походов на Android и Wear OS</span><span data-l="ua">Набір для походів на Android і Wear OS</span><span data-l="de">Wanderpaket für Android und Wear OS</span><span data-l="fr">Kit de randonnée pour Android et Wear OS</span></a><a href="https://serzhyale.github.io/Filler_Android/"><b>Filler</b><span data-l="en">Android and Wear OS storage filler</span><span data-l="ru">Заполнитель накопителя на Android и Wear OS</span><span data-l="ua">Заповнювач накопичувача на Android і Wear OS</span><span data-l="de">Speicherfüller für Android und Wear OS</span><span data-l="fr">Outil de remplissage de stockage pour Android et Wear OS</span></a><a href="https://knc.sza.od.ua/"><b>KnC: Kryvavitsa and the Monster</b><span data-l="en">Turn-based survival puzzle</span><span data-l="ru">Пошаговая головоломка на выживание</span><span data-l="ua">Покрокова головоломка на виживання</span><span data-l="de">Rundenbasiertes Überlebensrätsel</span><span data-l="fr">Puzzle de survie au tour par tour</span></a><a href="https://serzhyale.github.io/sza-windows-suite/"><b>SZA Windows Suite</b><span data-l="en">Windows application catalog and installer</span><span data-l="ru">Каталог и установщик приложений для Windows</span><span data-l="ua">Каталог і встановлювач програм для Windows</span><span data-l="de">Windows-Anwendungskatalog und Installer</span><span data-l="fr">Catalogue et installateur d\'applications Windows</span></a><a href="https://serzhyale.github.io/internal_IP_manager/"><b>IP Manager</b><span data-l="en">Windows local network device manager</span><span data-l="ru">Менеджер устройств локальной сети для Windows</span><span data-l="ua">Менеджер пристроїв локальної мережі для Windows</span><span data-l="de">Windows-Manager für lokale Netzwerkgeräte</span><span data-l="fr">Gestionnaire d\'appareils réseau local pour Windows</span></a><a href="https://sza.od.ua"><b>SZA</b><span>Portfolio</span></a></nav>',
      );
      var pages = siblingPages[own];
      if (pages) {
        container.querySelectorAll(".tools-grid a").forEach(function (a) {
          var href = a.getAttribute("href");
          if (href === "https://fastmediasorter.sza.od.ua/") {
            a.href = href + "index-" + own + ".html";
            return;
          }
          var m = href.match(/^https:\/\/serzhyale\.github\.io\/([^/]+)\/$/);
          if (m && pages[m[1]]) a.href = href + pages[m[1]];
        });
      }
    });
  document.querySelectorAll("[data-set-lang]").forEach(function (b) {
    b.addEventListener("click", function () {
      if (!own) return setLang(b.dataset.setLang);
      // Choosing RU, EN or UA on a locale page writes sza-lang, then navigates.
      try {
        localStorage.setItem("sza-lang", b.dataset.setLang);
      } catch (e) {}
      if (b.dataset.go) location.href = b.dataset.go;
    });
  });
  var q = new URLSearchParams(location.search).get("lang");
  if (q === "uk") q = "ua";
  var initial = (!own && (q === "ru" || q === "en" || q === "ua")) ? q : (document.documentElement.dataset.lang || "en");
  setLang(initial);
  var theme = document.getElementById("themeBtn");
  theme.addEventListener("click", function () {
    var next =
      document.documentElement.dataset.theme === "light" ? "dark" : "light";
    if (window.SzaUiKit && window.SzaUiKit.setTheme) {
      window.SzaUiKit.setTheme(next);
    } else {
      document.documentElement.dataset.theme = next;
    }
    localStorage.setItem("sza-theme", next);
    document.querySelector('meta[name="theme-color"]').content =
      next === "light" ? "#eef3ea" : "#0a0f0a";
    nameTheme(own || document.documentElement.dataset.lang);
  });
  // The feedback is a word in the page language, not a plain check mark: that
  // shape is action.confirm in ICON-SET, distinct from status.ok.
  var copyLabel =
    '<span data-l="en">Copy</span><span data-l="ru">Копировать</span><span data-l="ua">Копіювати</span><span data-l="de">Kopieren</span><span data-l="fr">Copier</span>';
  var copiedLabel =
    '<span data-l="en">Copied</span><span data-l="ru">Скопировано</span><span data-l="ua">Скопійовано</span><span data-l="de">Kopiert</span><span data-l="fr">Copié</span>';
  function copied(button) {
    button.innerHTML = copiedLabel;
    button.classList.add("done");
    setTimeout(function () {
      button.innerHTML = copyLabel;
      button.classList.remove("done");
    }, 1600);
  }
  function selectBoxCode(button) {
    var box = button.closest ? button.closest(".copybox") : null;
    var code = box ? box.querySelector("code") : null;
    if (code && window.getSelection) {
      var range = document.createRange();
      range.selectNodeContents(code);
      var sel = window.getSelection();
      if (sel) {
        sel.removeAllRanges();
        sel.addRange(range);
      }
    }
  }
  function fallback(text, button) {
    var box = document.createElement("textarea");
    box.value = text;
    box.style.cssText = "position:fixed;opacity:0";
    document.body.appendChild(box);
    box.select();
    var ok = false;
    try {
      ok = document.execCommand("copy");
    } catch (e) {}
    box.remove();
    if (ok) copied(button);
    else selectBoxCode(button);
  }
  document.querySelectorAll(".copy").forEach(function (button) {
    button.addEventListener("click", function () {
      var text = button.dataset.copy;
      if (window.SzaUiKit && window.SzaUiKit.copyText) {
        window.SzaUiKit.copyText(text).then(
          function (ok) {
            if (ok) copied(button);
            else selectBoxCode(button);
          },
          function () {
            window.SzaUiKit.copyText(text, true).then(function (ok) {
              if (ok) copied(button);
              else selectBoxCode(button);
            });
          },
        );
      } else if (navigator.clipboard) {
        navigator.clipboard.writeText(text).then(
          function () {
            copied(button);
          },
          function () {
            fallback(text, button);
          },
        );
      } else {
        fallback(text, button);
      }
    });
  });
  function openHash() {
    var item = document.getElementById(location.hash.slice(1));
    if (item && item.tagName === "DETAILS") {
      item.open = true;
      setTimeout(function () {
        item.scrollIntoView();
      }, 0);
    }
  }
  addEventListener("hashchange", openHash);
  openHash();

  // Offline 5-language site search (keyboard & screen-reader accessible)
  (function initSiteSearch() {
    var hdr = document.querySelector(".hdr-controls");
    if (!hdr) return;
    var labels = {
      en: { btn: "Search", ph: "Search FileDO docs...", empty: "No results", count: "results" },
      ru: { btn: "Поиск", ph: "Поиск по сайту FileDO...", empty: "Ничего не найдено", count: "результатов" },
      ua: { btn: "Пошук", ph: "Пошук по сайту FileDO...", empty: "Нічого не знайдено", count: "результатів" },
      de: { btn: "Suche", ph: "FileDO-Dokumentation durchsuchen...", empty: "Keine Ergebnisse", count: "Ergebnisse" },
      fr: { btn: "Rechercher", ph: "Rechercher dans FileDO...", empty: "Aucun résultat", count: "résultats" }
    };
    function curLang() {
      var l = document.documentElement.dataset.pageLang || document.documentElement.dataset.lang || "en";
      return labels[l] ? l : "en";
    }
    function basePrefix() {
      var p = location.pathname.replace(/\\/g, "/");
      if (p.indexOf("/de/commander/") !== -1 || p.indexOf("/fr/commander/") !== -1 ||
          p.indexOf("/de/guides/") !== -1 || p.indexOf("/fr/guides/") !== -1) return "../../";
      if (p.indexOf("/commander/") !== -1 || p.indexOf("/guides/") !== -1) return "../";
      return "";
    }
    var btn = document.createElement("button");
    btn.type = "button";
    btn.className = "theme-btn site-search-btn";
    btn.setAttribute("aria-label", labels[curLang()].btn);
    btn.textContent = labels[curLang()].btn;
    hdr.insertBefore(btn, hdr.firstChild);

    var dlg = null, input = null, list = null, status = null, activeIdx = -1;
    function ensureIndex(cb) {
      if (window.SZA_SITE_SEARCH_INDEX) { cb(); return; }
      var s = document.createElement("script");
      s.src = basePrefix() + "guides/search-index.js";
      s.onload = cb;
      document.head.appendChild(s);
    }
    function openSearch() {
      var l = curLang(), t = labels[l];
      if (!dlg) {
        dlg = document.createElement("div");
        dlg.setAttribute("role", "dialog");
        dlg.setAttribute("aria-modal", "true");
        dlg.setAttribute("aria-label", t.btn);
        dlg.style.cssText = "position:fixed;inset:0;z-index:9999;background:rgba(0,0,0,.65);display:flex;align-items:flex-start;justify-content:center;padding:10vh 16px;";
        var box = document.createElement("div");
        box.style.cssText = "width:100%;max-width:600px;background:var(--bg,#111);color:var(--fg,#eee);border:1px solid var(--border,#333);border-radius:12px;padding:16px;box-shadow:0 16px 48px rgba(0,0,0,.5);";
        input = document.createElement("input");
        input.type = "search";
        input.setAttribute("aria-label", t.ph);
        input.placeholder = t.ph;
        input.style.cssText = "width:100%;padding:10px 12px;font-size:16px;border-radius:8px;border:1px solid var(--border,#444);background:var(--surface,#1b1b1b);color:inherit;";
        status = document.createElement("div");
        status.setAttribute("aria-live", "polite");
        status.style.cssText = "font-size:12px;margin:8px 0;opacity:.75;";
        list = document.createElement("ul");
        list.setAttribute("role", "listbox");
        list.style.cssText = "list-style:none;margin:0;padding:0;max-height:50vh;overflow:auto;";
        box.appendChild(input);
        box.appendChild(status);
        box.appendChild(list);
        dlg.appendChild(box);
        document.body.appendChild(dlg);
        dlg.addEventListener("click", function (e) { if (e.target === dlg) closeSearch(); });
        input.addEventListener("input", render);
        input.addEventListener("keydown", function (e) {
          var items = list.querySelectorAll("a");
          if (e.key === "Escape") { closeSearch(); }
          else if (e.key === "ArrowDown") { e.preventDefault(); activeIdx = Math.min(activeIdx + 1, items.length - 1); highlight(items); }
          else if (e.key === "ArrowUp") { e.preventDefault(); activeIdx = Math.max(activeIdx - 1, 0); highlight(items); }
          else if (e.key === "Enter" && activeIdx >= 0 && items[activeIdx]) { e.preventDefault(); items[activeIdx].click(); }
        });
      }
      dlg.style.display = "flex";
      input.value = "";
      ensureIndex(function () { render(); input.focus(); });
    }
    function closeSearch() { if (dlg) { dlg.style.display = "none"; btn.focus(); } }
    function highlight(items) {
      for (var i = 0; i < items.length; i++) {
        items[i].style.background = i === activeIdx ? "rgba(128,128,128,.25)" : "transparent";
        items[i].setAttribute("aria-selected", i === activeIdx ? "true" : "false");
      }
    }
    function render() {
      var l = curLang(), t = labels[l], q = (input.value || "").trim().toLowerCase();
      var idx = window.SZA_SITE_SEARCH_INDEX || [];
      var hits = [];
      for (var i = 0; i < idx.length; i++) {
        var it = idx[i];
        var title = (it.title && it.title[l]) || it.url;
        var text = (it.text && it.text[l]) || "";
        if (!q || title.toLowerCase().indexOf(q) !== -1 || text.toLowerCase().indexOf(q) !== -1) {
          hits.push({ url: it.url, title: title });
        }
      }
      list.innerHTML = "";
      activeIdx = hits.length ? 0 : -1;
      status.textContent = hits.length ? (hits.length + " " + t.count) : t.empty;
      var pref = basePrefix() + (l === "de" ? "de/" : l === "fr" ? "fr/" : "");
      var qs = (l === "ru" || l === "ua") ? ("?lang=" + l) : "";
      for (var j = 0; j < hits.length; j++) {
        var li = document.createElement("li");
        li.setAttribute("role", "option");
        var a = document.createElement("a");
        a.href = pref + hits[j].url + qs;
        a.textContent = hits[j].title;
        a.style.cssText = "display:block;padding:8px 10px;border-radius:6px;text-decoration:none;color:inherit;";
        li.appendChild(a);
        list.appendChild(li);
      }
      highlight(list.querySelectorAll("a"));
    }
    btn.addEventListener("click", openSearch);
    document.addEventListener("keydown", function (e) {
      if (e.key === "/" && !e.ctrlKey && !e.metaKey && !e.altKey &&
          !/INPUT|TEXTAREA|SELECT/.test((document.activeElement || {}).tagName || "")) {
        e.preventDefault();
        openSearch();
      }
    });
  })();
})();

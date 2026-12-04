const e = new URL(window.__HERDR_ENTRY__ || "/builds/0.25.8-rc.1-497-9fd538017dcaa1ea/index.html", location);
  e.search = location.search;
  e.hash = location.hash;
  location.replace(e);

const e = new URL(window.__HERDR_ENTRY__ || "/builds/0.25.8-rc.15-512-66d54d9faff008bf/index.html", location);
  e.search = location.search;
  e.hash = location.hash;
  location.replace(e);

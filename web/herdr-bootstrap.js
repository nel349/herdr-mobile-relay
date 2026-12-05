const e = new URL(window.__HERDR_ENTRY__ || "/builds/0.25.8-rc.8-505-6492ab8d3b82ab6e/index.html", location);
  e.search = location.search;
  e.hash = location.hash;
  location.replace(e);

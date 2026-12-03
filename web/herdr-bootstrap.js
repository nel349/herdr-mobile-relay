const e = new URL(window.__HERDR_ENTRY__ || "/builds/0.25.2-491-6c5930054207e209/index.html", location);
  e.search = location.search;
  e.hash = location.hash;
  location.replace(e);

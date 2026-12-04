const e = new URL(window.__HERDR_ENTRY__ || "/builds/0.25.8-rc.3-500-7892c6ce7ff8e186/index.html", location);
  e.search = location.search;
  e.hash = location.hash;
  location.replace(e);

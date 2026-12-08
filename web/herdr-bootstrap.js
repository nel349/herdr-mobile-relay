const e = new URL(window.__HERDR_ENTRY__ || "/builds/0.25.8-rc.16-513-6676a83319b7ad95/index.html", location);
  e.search = location.search;
  e.hash = location.hash;
  location.replace(e);

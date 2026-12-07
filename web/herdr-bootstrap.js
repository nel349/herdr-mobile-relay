const e = new URL(window.__HERDR_ENTRY__ || "/builds/0.25.8-rc.14-511-01d5ba6172bfc573/index.html", location);
  e.search = location.search;
  e.hash = location.hash;
  location.replace(e);

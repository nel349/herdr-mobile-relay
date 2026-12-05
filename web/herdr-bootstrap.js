const e = new URL(window.__HERDR_ENTRY__ || "/builds/0.25.8-rc.5-502-db12d1d197340bdd/index.html", location);
  e.search = location.search;
  e.hash = location.hash;
  location.replace(e);

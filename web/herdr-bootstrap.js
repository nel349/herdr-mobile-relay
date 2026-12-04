const e = new URL(window.__HERDR_ENTRY__ || "/builds/0.25.6-495-ca309fa2b8e018af/index.html", location);
  e.search = location.search;
  e.hash = location.hash;
  location.replace(e);

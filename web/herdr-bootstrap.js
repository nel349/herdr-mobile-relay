const e = new URL(window.__HERDR_ENTRY__ || "/builds/0.25.7-496-cdc845c8ca4cb8e1/index.html", location);
  e.search = location.search;
  e.hash = location.hash;
  location.replace(e);

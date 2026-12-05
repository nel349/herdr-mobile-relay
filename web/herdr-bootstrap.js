const e = new URL(window.__HERDR_ENTRY__ || "/builds/0.25.8-rc.11-508-02a8f57e78a2ca34/index.html", location);
  e.search = location.search;
  e.hash = location.hash;
  location.replace(e);

const e = new URL(window.__HERDR_ENTRY__ || "/builds/0.25.8-rc.2-498-6c3a04824b396b77/index.html", location);
  e.search = location.search;
  e.hash = location.hash;
  location.replace(e);

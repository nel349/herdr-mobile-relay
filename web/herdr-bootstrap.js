const e = new URL(window.__HERDR_ENTRY__ || "/builds/0.25.8-rc.20-518-43d0a9a02ba73acc/index.html", location);
  e.search = location.search;
  e.hash = location.hash;
  location.replace(e);

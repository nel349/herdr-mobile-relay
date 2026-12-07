const e = new URL(window.__HERDR_ENTRY__ || "/builds/0.25.8-rc.13-510-ed29a30ddce3957b/index.html", location);
  e.search = location.search;
  e.hash = location.hash;
  location.replace(e);

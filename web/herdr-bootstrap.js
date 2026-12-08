const e = new URL(window.__HERDR_ENTRY__ || "/builds/0.25.8-rc.19-517-0015fb803399a8be/index.html", location);
  e.search = location.search;
  e.hash = location.hash;
  location.replace(e);

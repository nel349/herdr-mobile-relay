const e = new URL(window.__HERDR_ENTRY__ || "/builds/0.25.4-493-c03c50751e26dae7/index.html", location);
  e.search = location.search;
  e.hash = location.hash;
  location.replace(e);

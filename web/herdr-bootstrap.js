const e = new URL(window.__HERDR_ENTRY__ || "/builds/0.25.3-492-919ee5982378d4f4/index.html", location);
  e.search = location.search;
  e.hash = location.hash;
  location.replace(e);

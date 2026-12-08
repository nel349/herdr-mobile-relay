const e = new URL(window.__HERDR_ENTRY__ || "/builds/0.25.8-rc.17-515-ee728902ebf55bd3/index.html", location);
  e.search = location.search;
  e.hash = location.hash;
  location.replace(e);

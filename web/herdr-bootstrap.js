const e = new URL(window.__HERDR_ENTRY__ || "/builds/0.25.8-rc.2-499-283e7e9db1745864/index.html", location);
  e.search = location.search;
  e.hash = location.hash;
  location.replace(e);

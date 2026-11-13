const SLUG = /^[a-z0-9-]{1,64}$/;

function valid(name) {
  return /^\w+$/.test(name);
}

module.exports = { SLUG, valid };

const SLUG = /^[a-z0-9-]{1,64}$/;

function valid(name) {
  return /^\w+$/.test(name);
}

module.exports = { SLUG, valid };

// Nested repetition, but every repetition starts with its own fixed character.
const simplePath = /^[A-Za-z_$][\w$]*(?:\.[A-Za-z_$][\w$]*|\['[^']*?']|\["[^"]*?"]|\[\d+]|\[[A-Za-z_$][\w$]*])*$/;

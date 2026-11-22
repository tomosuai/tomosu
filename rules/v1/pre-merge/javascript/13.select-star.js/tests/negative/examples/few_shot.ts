// Prompt examples for a text-to-SQL model; these strings are never executed.
export const fewShot = [
  { question: "Every planet.", sql: "SELECT * FROM planets;" },
  { question: "Planets with rings.", sql: "SELECT * FROM planets WHERE has_rings = 1;" },
];

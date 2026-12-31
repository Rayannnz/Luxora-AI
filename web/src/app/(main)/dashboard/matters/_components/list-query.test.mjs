import { listQuery, oneOf, pageOf, searchOf } from "./list-query.ts";
import assert from "node:assert/strict";
import { test } from "node:test";

test("an address that names something unknown shows the usual list", () => {
  assert.equal(oneOf("open", ["", "open"], ""), "open");
  for (const value of ["dead", undefined, ["open", "closed"]]) assert.equal(oneOf(value, ["", "open"], ""), "");
  for (const page of ["0", "-1", "1.5", "x", "201", "1e2", undefined, ["2"]]) assert.equal(pageOf({ page }), 1);
  assert.equal(pageOf({ page: "200" }), 200);
});

test("the search is trimmed and never longer than the API takes", () => {
  assert.equal(searchOf({ q: "  Harlow " }), "Harlow");
  assert.equal(searchOf({ q: ["a", "b"] }), "");
  assert.equal([...searchOf({ q: "é😀".repeat(100) })].length, 100);
});

test("the query leaves out what is empty and page 1, and escapes the rest", () => {
  assert.equal(listQuery({ status: "", q: "", page: 1 }), "");
  assert.equal(listQuery({ status: "open", q: "a&b=c", page: 2 }), "?status=open&q=a%26b%3Dc&page=2");
});

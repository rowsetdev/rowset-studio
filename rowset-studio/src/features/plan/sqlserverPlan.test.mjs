import assert from "node:assert/strict";
import test from "node:test";
import { missingIndexName } from "./executionflow/parsers/sqlserver.js";

test("suggested SQL Server index names are ix_<table>_<keys> and fit 128 characters", () => {
  assert.equal(missingIndexName("Orders", ["CustomerID", "OrderDate"]), "ix_Orders_CustomerID_OrderDate");
  const long = missingIndexName("Orders", Array.from({ length: 20 }, (_, i) => `SomeRatherLongColumnName${i}`));
  assert.equal(long.length, 128);
  assert.match(long, /^ix_Orders_SomeRatherLongColumnName0_.*_[0-9a-f]{8}$/);
  const other = missingIndexName("Orders", Array.from({ length: 20 }, (_, i) => `SomeRatherLongColumnName${i + 1}`));
  assert.notEqual(long, other, "two long names that share a prefix stay apart");
  assert.equal(missingIndexName("Orders", Array.from({ length: 20 }, (_, i) => `SomeRatherLongColumnName${i}`)), long, "the name is stable");
});

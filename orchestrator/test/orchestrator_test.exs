defmodule OrchestratorTest do
  use ExUnit.Case, async: true

  @true_sys System.find_executable("true") || "/bin/true"
  @sh System.find_executable("sh") || "/bin/sh"

  test "run_agent spawns a Port and collects exit status" do
    assert {:ok, _, 0} = Orchestrator.run_agent("hello-agent", @true_sys, [], 5_000)
  end

  test "run_agent streams stdin to a Port process and collects output" do
    assert {:ok, "hello-agent", 0} =
             Orchestrator.run_agent("hello-agent", @sh, ["-c", ~s(read l; printf '%s' "$l")], 5_000)
  end

  test "run_many fans out background multi-agent tasks concurrently" do
    results = Orchestrator.run_many(["a", "b", "c"], @true_sys, [], 5_000)
    assert length(results) == 3
    assert Enum.all?(results, fn {:ok, _, 0} -> true; _ -> false end)
  end
end

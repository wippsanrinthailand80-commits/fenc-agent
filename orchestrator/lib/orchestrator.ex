defmodule Orchestrator do
  @moduledoc """
  Phase 5: Elixir orchestrator for **background multi-agent** work.

  Each agent runs as a supervised `Task` driving an external **Port**
  (`Port.open({:spawn_executable, _})`); no NIF. Use `run_agent/4` for one
  agent or `run_many/3` to fan out many agents concurrently. In production
  `executable` is the FenC `host-go` binary; a fresh `host-go` process per
  agent gives isolation. (gRPC is a future transport; Port needs no server.)
  """

  @default_timeout 30_000

  @doc "Run one agent: spawn `executable`, stream `input`, collect output + exit status."
  def run_agent(input, executable, args \\ [], timeout \\ @default_timeout) do
    task = Task.async(fn -> spawn_port(executable, args, input, timeout) end)
    Task.await(task, timeout + 1_000)
  end

  @doc "Fan out many agents concurrently (background multi-agent)."
  def run_many(inputs, executable, args \\ [], timeout \\ @default_timeout) when is_list(inputs) do
    inputs
    |> Enum.map(fn input -> Task.async(fn -> spawn_port(executable, args, input, timeout) end) end)
    |> Enum.map(fn task -> Task.await(task, timeout + 1_000) end)
  end

  defp spawn_port(executable, args, input, timeout) do
    port =
      Port.open({:spawn_executable, executable}, [
        :binary,
        :exit_status,
        :stderr_to_stdout,
        args: args
      ])

    Port.command(port, input <> "\n")
    collect(port, [], timeout)
  end

  defp collect(port, acc, timeout) do
    receive do
      {^port, {:data, data}} ->
        collect(port, [data | acc], timeout)

      {^port, {:exit_status, status}} ->
        {:ok, acc |> Enum.reverse() |> IO.iodata_to_binary() |> String.trim_trailing(), status}
    after
      timeout ->
        Port.close(port)
        {:error, :timeout}
    end
  end
end

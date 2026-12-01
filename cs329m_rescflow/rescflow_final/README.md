# RescFlow

RescFlow reads a Go program and works out a **cleanup plan** for moving it to Rust: who owns
each file, database transaction and lock, and when each one must be closed or released. Each
resource gets one of three answers:

- **A**: one safe plan. RescFlow can write the Rust itself.
- **B**: two valid plans, plus a rule for choosing between them.
- **C**: a person has to decide. RescFlow writes a review report with the question and the options.

The plan can be turned into Rust by RescFlow's templates, or handed to an LLM translator.

**Start with [`REPORT.md`](REPORT.md)**, a plain-language report on the tool and every experiment.

## What's in this folder

| Folder | What it holds |
|---|---|
| [`tool/`](tool/) | RescFlow itself: the Go analysis, the Rust runtime library, the test programs, and the scripts that run every experiment. See [`tool/README.md`](tool/README.md). |
| [`experiments/1_benchmarks/`](experiments/1_benchmarks/) | Small test programs, sealed test sets and open-source packages: does RescFlow's Rust behave exactly like the Go? |
| [`experiments/2_translation/`](experiments/2_translation/) | Two ways to turn RescFlow's plan into Rust for more programs: Rustygo for the plain code, or an LLM that follows the plan. |
| [`experiments/3_real_code/`](experiments/3_real_code/) | RescFlow on 465 real GitHub functions and 120 real bug fixes, before and after the improvements. |
| [`sample/`](sample/) | How the real-code sample was drawn, and the labels from two independent labelers. |
| [`presentation/`](presentation/) | Slides from the earlier presentation. |

Every experiment folder has a `README.md` that gives the headline numbers and the command that
produced them.

## Quick start

Requires Go 1.26+ (tested with 1.27.4), and Rust only for generated code.

```sh
cd tool
go build -o rescflow ./cmd/rescflow
./rescflow -format text ./benchmarks/01_local          # the plan, as text
./rescflow -format review ./benchmarks/...             # review reports for category C
./rescflow -emit-rust out ./benchmarks/01_local        # write the Rust project
```

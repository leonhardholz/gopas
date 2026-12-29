{ Sorts the integers of the input. The numbers are never in memory together:
  they are spread over two temporary files and merged again, until one sorted
  run is left. Each file has a buffer variable, such as f^, that shows its next
  number before it is read. }

program mergesort(input, output);

type
  numbers = file of integer;

var
  data, a, b: numbers;
  n, runs, column: integer;

{ Copies one run, which ends before a smaller number. }
procedure copyrun(var from, dest: numbers);
var
  last: integer;
  done: boolean;
begin
  repeat
    last := from^;
    write(dest, last);
    get(from);
    if eof(from) then done := true
    else done := from^ < last
  until done
end;

{ Writes the runs of data to a and b in turn. }
procedure distribute;
var
  first: boolean;
begin
  reset(data);
  rewrite(a);
  rewrite(b);
  first := true;
  while not eof(data) do begin
    if first then copyrun(data, a)
    else copyrun(data, b);
    first := not first
  end
end;

{ Merges one run of a and one of b into data. }
procedure mergerun;
var
  ina, inb: boolean;

  procedure take(var from: numbers; var more: boolean);
  var
    last: integer;
  begin
    last := from^;
    write(data, last);
    get(from);
    if eof(from) then more := false
    else more := from^ >= last
  end;

begin
  ina := not eof(a);
  inb := not eof(b);
  while ina or inb do
    if not inb then take(a, ina)
    else if not ina then take(b, inb)
    else if a^ <= b^ then take(a, ina)
    else take(b, inb)
end;

begin
  rewrite(data);
  while not eof do begin
    while not eoln do begin
      read(n);
      write(data, n);
      while (input^ = ' ') and not eoln do get(input)
    end;
    readln
  end;

  repeat
    distribute;
    reset(a);
    reset(b);
    rewrite(data);
    runs := 0;
    while not (eof(a) and eof(b)) do begin
      mergerun;
      runs := runs + 1
    end
  until runs <= 1;

  reset(data);
  column := 0;
  while not eof(data) do begin
    read(data, n);
    write(n:6);
    column := column + 1;
    if column mod 8 = 0 then writeln
  end;
  if column mod 8 <> 0 then writeln
end.

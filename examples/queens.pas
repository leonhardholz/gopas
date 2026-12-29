{ Places eight queens on a chessboard so that none attacks another, draws the
  first solution and counts all of them. The rows and diagonals that are under
  attack are sets, so a square is tested with three "in" operations. }

program queens(output);

const
  size = 8;

type
  line = 1..size;

var
  row: array [line] of line; { the row of the queen in each column }
  rows: set of line;
  rising: set of 2..16;      { column + row }
  falling: set of 1..15;     { column - row + size }
  solutions: integer;

procedure draw;
var
  r, c: line;
begin
  for r := size downto 1 do begin
    write(r:1);
    for c := 1 to size do
      if row[c] = r then write(' Q')
      else write(' .');
    writeln
  end;
  writeln('  a b c d e f g h')
end;

procedure place(column: integer);
var
  r: line;
begin
  if column > size then begin
    solutions := solutions + 1;
    if solutions = 1 then draw
  end
  else
    for r := 1 to size do
      if not ((r in rows) or (column + r in rising)
        or (column - r + size in falling)) then begin
        row[column] := r;
        rows := rows + [r];
        rising := rising + [column + r];
        falling := falling + [column - r + size];
        place(column + 1);
        rows := rows - [r];
        rising := rising - [column + r];
        falling := falling - [column - r + size]
      end
end;

begin
  rows := [];
  rising := [];
  falling := [];
  solutions := 0;
  place(1);
  writeln(solutions:1, ' solutions')
end.

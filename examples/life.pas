{ The Game of Life by John Conway: a cell is alive in the next generation when
  it has three living neighbours, or two and is alive already. A glider moves
  one square down and to the right every four generations. The left and right
  edges are joined, and so are the upper and lower ones. }

program life(output);

const
  height = 7;
  width = 12;
  generations = 8;

type
  board = array [0..6, 0..11] of boolean;

var
  world: board;
  row, column, generation: integer;

function neighbours(var b: board; row, column: integer): integer;
var
  i, j, n: integer;
begin
  n := 0;
  for i := row - 1 to row + 1 do
    for j := column - 1 to column + 1 do
      if ((i <> row) or (j <> column))
        and b[(i + height) mod height, (j + width) mod width] then
        n := n + 1;
  neighbours := n
end;

procedure step(var b: board);
var
  old: board;
  i, j: integer;
begin
  old := b;
  for i := 0 to height - 1 do
    for j := 0 to width - 1 do
      case neighbours(old, i, j) of
        2: ;
        3: b[i, j] := true;
        0, 1, 4, 5, 6, 7, 8: b[i, j] := false
      end
end;

procedure show(var b: board);
var
  i, j: integer;
begin
  for i := 0 to height - 1 do begin
    for j := 0 to width - 1 do
      if b[i, j] then write('#')
      else write('.');
    writeln
  end;
  writeln
end;

begin
  for row := 0 to height - 1 do
    for column := 0 to width - 1 do world[row, column] := false;
  world[0, 1] := true;
  world[1, 2] := true;
  world[2, 0] := true;
  world[2, 1] := true;
  world[2, 2] := true;
  show(world);
  for generation := 1 to generations do begin
    step(world);
    if generation mod 4 = 0 then show(world)
  end
end.

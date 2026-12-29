{ Solves systems of linear equations by Gaussian elimination. The procedures
  take conformant arrays, a feature of Level 1 of the standard, so the same
  ones work for systems of any size. }

program equations(output);

var
  a: array [1..2, 1..3] of real;
  b: array [1..3, 1..4] of real;
  x: array [1..2] of real;
  y: array [1..3] of real;

{ Each row of m has the coefficients of one equation and its right side. m is
  a value parameter, so the array of the caller keeps its contents. }
procedure solve(m: array [first..last: integer; left..right: integer] of real;
  var x: array [low..high: integer] of real);
var
  i, j, k, pivot: integer;
  factor, t: real;
begin
  for k := first to last do begin
    { The largest coefficient of the column makes the smallest error. }
    pivot := k;
    for i := k + 1 to last do
      if abs(m[i, k]) > abs(m[pivot, k]) then pivot := i;
    for j := left to right do begin
      t := m[k, j];
      m[k, j] := m[pivot, j];
      m[pivot, j] := t
    end;
    for i := k + 1 to last do begin
      factor := m[i, k] / m[k, k];
      for j := k to right do m[i, j] := m[i, j] - factor * m[k, j]
    end
  end;
  for i := last downto first do begin
    t := m[i, right];
    for j := i + 1 to last do t := t - m[i, j] * x[j];
    x[i] := t / m[i, i]
  end
end;

procedure show(x: array [low..high: integer] of real);
var
  i: integer;
begin
  for i := low to high do write('  x', i:1, ' =', x[i]:7:3);
  writeln
end;

begin
  { 2 x1 + x2 = 5, x1 - 3 x2 = -1 }
  a[1, 1] := 2;  a[1, 2] := 1;   a[1, 3] := 5;
  a[2, 1] := 1;  a[2, 2] := -3;  a[2, 3] := -1;
  solve(a, x);
  show(x);

  { x2 + 2 x3 = 8, x1 + x2 + x3 = 6, 4 x1 - x2 = 2 }
  b[1, 1] := 0;  b[1, 2] := 1;   b[1, 3] := 2;  b[1, 4] := 8;
  b[2, 1] := 1;  b[2, 2] := 1;   b[2, 3] := 1;  b[2, 4] := 6;
  b[3, 1] := 4;  b[3, 2] := -1;  b[3, 3] := 0;  b[3, 4] := 2;
  solve(b, y);
  show(y)
end.

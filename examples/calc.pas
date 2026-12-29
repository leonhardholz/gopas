{ A calculator. Each line of the input is an expression with + - * / and
  parentheses, and its value is written. The functions call each other in the
  way the grammar of an expression does. After an error a goto leaves all of
  them at once and goes on with the next line. }

program calc(input, output);

label
  1;

var
  column: integer;
  value: real;

procedure error;
begin
  readln;
  writeln('error in column ', column:1);
  goto 1
end;

procedure advance;
begin
  get(input);
  column := column + 1
end;

procedure blanks;
begin
  while (input^ = ' ') and not eoln do advance
end;

function expression: real;
var
  sum: real;

  function factor: real;
  var
    number, scale: real;
  begin
    blanks;
    if input^ = '-' then begin
      advance;
      factor := -factor
    end
    else if input^ = '(' then begin
      advance;
      factor := expression;
      if input^ <> ')' then error;
      advance
    end
    else if input^ in ['0'..'9'] then begin
      number := 0;
      while input^ in ['0'..'9'] do begin
        number := 10 * number + (ord(input^) - ord('0'));
        advance
      end;
      if input^ = '.' then begin
        advance;
        scale := 1;
        while input^ in ['0'..'9'] do begin
          scale := scale / 10;
          number := number + scale * (ord(input^) - ord('0'));
          advance
        end
      end;
      factor := number
    end
    else error;
    blanks
  end;

  function term: real;
  var
    product, divisor: real;
  begin
    product := factor;
    while input^ in ['*', '/'] do
      if input^ = '*' then begin
        advance;
        product := product * factor
      end
      else begin
        advance;
        divisor := factor;
        if divisor = 0 then error;
        product := product / divisor
      end;
    term := product
  end;

begin
  sum := term;
  while input^ in ['+', '-'] do
    if input^ = '+' then begin
      advance;
      sum := sum + term
    end
    else begin
      advance;
      sum := sum - term
    end;
  expression := sum
end;

begin
1:
  while not eof do begin
    column := 1;
    value := expression;
    if not eoln then error;
    readln;
    writeln(value:1:4)
  end
end.

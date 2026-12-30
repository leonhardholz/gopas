{ Counts how often each word occurs in the input and lists the words in
  alphabetical order. The words are kept in a binary tree of records that are
  linked by pointers. }

program words(input, output);

const
  maxlength = 16;

type
  word = packed array [1..maxlength] of char;
  link = ^node;
  node = record
    text: word;
    count: integer;
    left, right: link
  end;

var
  root: link;
  w: word;
  found: boolean;

{ Converts a letter to lower case. It takes the letters to be adjacent, as they
  are in ASCII. }
function lower(c: char): char;
begin
  if c in ['A'..'Z'] then lower := chr(ord(c) - ord('A') + ord('a'))
  else lower := c
end;

{ Reads the next word. A longer one is cut. }
procedure next(var w: word; var found: boolean);
var
  length, i: integer;
  c: char;
begin
  for i := 1 to maxlength do w[i] := ' ';
  length := 0;
  c := ' ';
  while not eof and not (c in ['a'..'z']) do begin
    read(c);
    c := lower(c)
  end;
  found := c in ['a'..'z'];
  while c in ['a'..'z'] do begin
    if length < maxlength then begin
      length := length + 1;
      w[length] := c
    end;
    if eof then c := ' '
    else begin
      read(c);
      c := lower(c)
    end
  end
end;

procedure count(var tree: link; var w: word);
begin
  if tree = nil then begin
    new(tree);
    tree^.text := w;
    tree^.count := 1;
    tree^.left := nil;
    tree^.right := nil
  end
  else if w < tree^.text then count(tree^.left, w)
  else if w > tree^.text then count(tree^.right, w)
  else tree^.count := tree^.count + 1
end;

procedure list(tree: link);
begin
  if tree <> nil then
    with tree^ do begin
      list(left);
      writeln(count:5, ' ', text);
      list(right)
    end
end;

begin
  root := nil;
  next(w, found);
  while found do begin
    count(root, w);
    next(w, found)
  end;
  list(root)
end.

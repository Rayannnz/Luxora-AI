"use client";

import { zodResolver } from "@hookform/resolvers/zod";
import { Controller, useForm } from "react-hook-form";

import { Button } from "@/components/ui/button";
import { Card, CardContent, CardDescription, CardFooter, CardHeader, CardTitle } from "@/components/ui/card";
import { Checkbox } from "@/components/ui/checkbox";
import { Field, FieldError, FieldLabel, FieldLegend, FieldSet } from "@/components/ui/field";
import { Input } from "@/components/ui/input";
import { NativeSelect, NativeSelectOption } from "@/components/ui/native-select";

import { saveBusinessHours } from "./actions";
import { FormField } from "./form-field";
import { type BusinessHoursValues, businessHoursSchema, type SavedBusinessHours, TIMEZONES, WEEKDAYS } from "./schema";
import { useSave } from "./use-save";

const DAY_LABELS: Record<(typeof WEEKDAYS)[number], string> = {
  mon: "Monday",
  tue: "Tuesday",
  wed: "Wednesday",
  thu: "Thursday",
  fri: "Friday",
  sat: "Saturday",
  sun: "Sunday",
};

export function BusinessHoursForm({ saved }: { saved: SavedBusinessHours }) {
  // A saved timezone that the list does not offer is shown as it is. Saving asks for one of the list.
  const timezones: readonly string[] = TIMEZONES;
  const offered = timezones.includes(saved.timezone) ? timezones : [...timezones, saved.timezone];
  const form = useForm<BusinessHoursValues>({
    resolver: zodResolver(businessHoursSchema),
    values: saved as BusinessHoursValues,
  });
  const { pending, save } = useSave(form);

  return (
    <form
      noValidate
      onSubmit={form.handleSubmit((values) => save(() => saveBusinessHours(values), "Saved business hours"))}
    >
      <Card>
        <CardHeader>
          <CardTitle className="leading-none">Business hours</CardTitle>
          <CardDescription>
            Email and Clio changes are received and queued around the clock. The system acts on them only inside these
            hours, and starts nothing new from the closing time on.
          </CardDescription>
        </CardHeader>
        <CardContent className="flex flex-col gap-5">
          <FormField
            control={form.control}
            name="timezone"
            label="Timezone"
            description="Due dates and business hours both follow this timezone, including daylight saving."
            render={(field, props) => (
              <NativeSelect {...field} {...props}>
                {offered.map((timezone) => (
                  <NativeSelectOption key={timezone} value={timezone}>
                    {timezone.replaceAll("_", " ")}
                  </NativeSelectOption>
                ))}
              </NativeSelect>
            )}
          />

          <div className="grid max-w-md grid-cols-2 gap-5">
            <FormField
              control={form.control}
              name="opensAt"
              label="Opens at"
              render={(field, props) => <Input {...field} {...props} type="time" />}
            />
            <FormField
              control={form.control}
              name="closesAt"
              label="Closes at"
              render={(field, props) => <Input {...field} {...props} type="time" />}
            />
          </div>

          <Controller
            control={form.control}
            name="days"
            render={({ field, fieldState }) => (
              <FieldSet className="gap-2" data-invalid={fieldState.invalid}>
                <FieldLegend variant="label">Working days</FieldLegend>
                <div className="flex flex-wrap gap-x-5 gap-y-2">
                  {WEEKDAYS.map((day) => (
                    <Field key={day} orientation="horizontal" className="w-auto">
                      <Checkbox
                        id={`day-${day}`}
                        checked={field.value.includes(day)}
                        onCheckedChange={(checked) => {
                          const chosen = checked ? [...field.value, day] : field.value.filter((item) => item !== day);
                          // Keep the days in calendar order whatever order they were ticked in.
                          field.onChange(WEEKDAYS.filter((item) => chosen.includes(item)));
                        }}
                      />
                      <FieldLabel htmlFor={`day-${day}`} className="font-normal">
                        {DAY_LABELS[day]}
                      </FieldLabel>
                    </Field>
                  ))}
                </div>
                {fieldState.invalid && <FieldError errors={[fieldState.error]} />}
              </FieldSet>
            )}
          />
        </CardContent>
        <CardFooter>
          <Button type="submit" disabled={pending}>
            Save business hours
          </Button>
        </CardFooter>
      </Card>
    </form>
  );
}
